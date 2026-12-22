package megatest

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Wait says why a transfer receives no data.
type Wait string

const (
	// Stall is a transfer that MEGAcmd thinks is running.
	Stall Wait = "stall"
	// Quota is a transfer that waits until the transfer quota comes back.
	Quota Wait = "quota"
)

// FileTime is the modification time of every downloaded file.
var FileTime = time.Date(2024, 1, 2, 3, 4, 6, 0, time.UTC)

// File is what a link leads to. The file arrives at once, except that After bytes wait first when
// Wait is set.
type File struct {
	Name    string
	Content string
	Wait    Wait
	After   int
}

// TransferServer is the part of MEGAcmd's server that keeps transfers. It lives in the test, so a transfer
// goes on when the command that started it ends. What it does follows MEGAcmd's source.
type TransferServer struct {
	t testing.TB

	mutex     sync.Mutex
	files     map[string]*File // By link.
	transfers []*transfer      // The unfinished ones.
	started   int              // Number of transfers so far, which is also the tag of the last one.
	quota     bool             // Used up.
	received  map[string]int   // Bytes from MEGA by link.
	clients   map[*client]bool
	changed   chan struct{} // Closed at the next change of a transfer.
}

// transfer is one download.
type transfer struct {
	tag     string
	link    string
	target  string // Path of the finished file.
	partial string // Path of the file while it arrives.
	size    int    // Bytes in the partial file.
	paused  bool
	ended   chan struct{} // Closed at the end.
	path    string        // Path of the finished file; empty when the transfer was cancelled.
}

// client is a running command.
type client struct {
	mutex      sync.Mutex
	connection net.Conn
}

// response is one message to a command. The last one has an exit code.
type response struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   *int   `json:"exit"`
	Script bool   `json:"script"` // The script decides instead.
}

func (c *client) send(message response) {
	line, err := json.Marshal(message)
	if err != nil {
		panic(err)
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.connection.Write(append(line, '\n')) // An error means that the command has ended.
}

func (c *client) exit(code int, stdout, stderr string) {
	c.send(response{Stdout: stdout, Stderr: stderr, Exit: &code})
}

// Serve starts a server for mega-get with these links and for mega-transfers. Other links and
// commands follow the script.
func (f *Fake) Serve(files map[string]File) *TransferServer {
	f.t.Helper()
	server := &TransferServer{
		t: f.t, files: map[string]*File{}, received: map[string]int{}, clients: map[*client]bool{}, changed: make(chan struct{}),
	}
	for link, file := range files {
		server.files[link] = &file
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { listener.Close() })
	if err := os.WriteFile(filepath.Join(f.Dir, serverFile), []byte(listener.Addr().String()), 0o666); err != nil {
		f.t.Fatal(err)
	}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go server.serve(&client{connection: connection})
		}
	}()
	return server
}

func (s *TransferServer) serve(c *client) {
	defer c.connection.Close()
	reader := bufio.NewReader(c.connection)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	var command call
	if err := json.Unmarshal(line, &command); err != nil {
		s.t.Errorf("fake MEGAcmd: %v", err)
		return
	}
	gone := make(chan struct{})
	go func() {
		io.Copy(io.Discard, reader) // Ends with the command.
		close(gone)
	}()

	s.mutex.Lock()
	s.clients[c] = true
	if s.quota {
		c.send(response{Stderr: quotaBox}) // MEGAcmd greets a new command with it.
	}
	s.mutex.Unlock()
	defer func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		delete(s.clients, c)
	}()
	switch command.Verb {
	case "get":
		s.get(c, command.Arguments, gone)
	case "transfers":
		s.listOrChange(c, command.Arguments)
	default:
		c.send(response{Script: true})
	}
}

const (
	quotaText = "Transfer quota exceeded. You can't continue downloading as you've used all of the transfer quota available to you.\n"
	quotaBox  = " -----------------------------------------------------------------------------\n" +
		"|   Transfer quota exceeded. You can't continue downloading as you've used    |\n" +
		"|              all of the transfer quota available to you.                    |\n" +
		" -----------------------------------------------------------------------------\n"
)

// get is mega-get with a link and a folder.
func (s *TransferServer) get(c *client, arguments []string, gone chan struct{}) {
	words := positional(arguments)
	s.mutex.Lock()
	file := s.files[words[0]]
	if file == nil {
		s.mutex.Unlock()
		c.send(response{Script: true})
		return
	}
	t, message, code := s.start(words[0], file, words[1])
	s.mutex.Unlock()
	if t == nil {
		c.exit(code, message, "")
		return
	}
	select {
	case <-gone: // The transfer goes on.
	case <-t.ended:
		if t.path == "" {
			c.exit(13, "", "Download failed. error code: Incomplete\n")
		} else {
			c.exit(0, "Download finished: "+t.path+"\n", "")
		}
	}
}

// start begins a transfer, or returns what mega-get prints and its exit code. The caller holds the
// mutex.
func (s *TransferServer) start(link string, file *File, folder string) (t *transfer, message string, code int) {
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return nil, folder + " is not a valid Download Folder\n", 55
	}
	if s.quota {
		return nil, "Transfer not started. " + quotaText, 17
	}
	target := filepath.Join(folder, file.Name)
	info, err := os.Stat(target)
	if content, readErr := os.ReadFile(target); err == nil && readErr == nil && string(content) == file.Content && info.ModTime().Equal(FileTime) {
		return nil, "Download finished: " + target + "\n", 0
	}
	if slices.ContainsFunc(s.transfers, func(other *transfer) bool { return other.target == target }) {
		return nil, "Download failed. error code: Already exists\n", 12
	}
	s.started++
	t = &transfer{
		tag: strconv.Itoa(s.started), link: link, target: target,
		partial: filepath.Join(folder, fmt.Sprintf(".getxfer.1.%d.mega", s.started)), ended: make(chan struct{}),
	}
	s.transfers = append(s.transfers, t)
	s.advance(t)
	return t, "", 0
}

// advance receives what a transfer can receive and finishes a complete file. The caller holds the
// mutex.
func (s *TransferServer) advance(t *transfer) {
	defer s.change()
	file := s.files[t.link]
	if t.paused || s.quota {
		return
	}
	size := len(file.Content)
	if file.Wait != "" {
		size = file.After
	}
	if s.check(os.WriteFile(t.partial, []byte(file.Content[:size]), 0o666)) {
		return
	}
	s.received[t.link] += size - t.size
	t.size = size
	if file.Wait == Quota {
		s.quota = true
		for c := range s.clients {
			c.send(response{Stderr: quotaBox})
		}
	}
	if file.Wait != "" {
		return
	}
	t.path = t.target
	extension := filepath.Ext(t.target)
	for n := 1; ; n++ {
		if _, err := os.Lstat(t.path); err != nil {
			break
		}
		t.path = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(t.target, extension), n, extension)
	}
	s.check(os.Chtimes(t.partial, FileTime, FileTime))
	s.check(os.Rename(t.partial, t.path))
	s.end(t)
}

// check fails the test for an error and reports whether there is one.
func (s *TransferServer) check(err error) bool {
	if err != nil {
		s.t.Errorf("fake MEGAcmd: %v", err)
	}
	return err != nil
}

func (s *TransferServer) end(t *transfer) {
	s.transfers = slices.DeleteFunc(s.transfers, func(other *transfer) bool { return other == t })
	close(t.ended)
}

func (s *TransferServer) change() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// listOrChange is mega-transfers.
func (s *TransferServer) listOrChange(c *client, arguments []string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	options := map[string]string{"--limit": "10"}
	for _, argument := range arguments {
		if name, value, found := strings.Cut(argument, "="); found {
			options[name] = value
		}
	}
	if !strings.HasPrefix(arguments[0], "--") {
		s.changeTransfers(c, arguments[0], arguments[1:])
		return
	}
	if len(s.transfers) == 0 {
		c.exit(0, "\n", "")
		return
	}
	limit, err := strconv.Atoi(options["--limit"])
	s.check(err)
	columns, separator := strings.Split(options["--output-cols"], ","), options["--col-separator"]
	output := strings.Join(columns, separator) + "\n"
	for i, t := range s.transfers {
		if i == limit {
			output = fmt.Sprintf(" ...  Showing first %d transfers ...\n", limit) + output
			break
		}
		size := len(s.files[t.link].Content)
		values := map[string]string{
			"TAG": t.tag, "STATE": t.state(s.quota),
			"PROGRESS":    fmt.Sprintf("%.2f%% of %10d B", 100*float64(t.size)/float64(size), size),
			"DESTINYPATH": t.target,
		}
		if runtime.GOOS == "windows" {
			values["DESTINYPATH"] = `\\?\` + t.target // mega-get passes paths on in this form.
		}
		for i, column := range columns {
			if i > 0 {
				output += separator
			}
			output += values[column]
		}
		output += "\n"
	}
	c.exit(0, output, "")
}

func (t *transfer) state(quota bool) string {
	switch {
	case t.paused:
		return "PAUSED"
	case quota:
		return "RETRYING"
	default:
		return "ACTIVE"
	}
}

// changeTransfers cancels, pauses, or resumes transfers. The caller holds the mutex.
func (s *TransferServer) changeTransfers(c *client, option string, tags []string) {
	code, stdout, stderr := 0, "", ""
	for _, tag := range tags {
		i := slices.IndexFunc(s.transfers, func(t *transfer) bool { return t.tag == tag })
		if i < 0 {
			code, stderr = 53, stderr+"Could not find transfer with tag: "+tag+"\n"
			continue
		}
		t := s.transfers[i]
		switch option {
		case "-c":
			s.check(os.Remove(t.partial))
			s.end(t)
			s.change()
		case "-p":
			t.paused = true
			s.change()
		case "-r":
			t.paused = false
			s.advance(t)
		default:
			s.t.Errorf("fake MEGAcmd: unexpected option %q of mega-transfers", option)
		}
		stdout += "Transfer " + tag + " changed successfully.\n"
	}
	c.exit(code, stdout, stderr)
}

// Unblock lets the transfers of a link receive the rest of their file. It also ends the wait for
// quota.
func (s *TransferServer) Unblock(link string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.files[link].Wait == Quota {
		s.quota = false
	}
	s.files[link].Wait = ""
	for _, t := range slices.Clone(s.transfers) {
		if t.link == link {
			s.advance(t)
		}
	}
}

// Transfers returns the unfinished transfers as the name of the file and the state.
func (s *TransferServer) Transfers() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	var transfers []string
	for _, t := range s.transfers {
		transfers = append(transfers, filepath.Base(t.target)+" "+t.state(s.quota))
	}
	return transfers
}

// Received returns how many bytes of a link came from MEGA.
func (s *TransferServer) Received(link string) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.received[link]
}

// AwaitTransfers waits until the unfinished transfers are these, in the form of Transfers.
func (s *TransferServer) AwaitTransfers(want ...string) {
	s.t.Helper()
	limit := time.After(waitLimit)
	for {
		s.mutex.Lock()
		changed := s.changed
		s.mutex.Unlock()
		got := s.Transfers()
		if slices.Equal(got, want) {
			return
		}
		select {
		case <-changed:
		case <-limit:
			s.t.Fatalf("transfers are %q, want %q", got, want)
		}
	}
}
