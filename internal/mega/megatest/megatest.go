// Package megatest installs a fake MEGAcmd whose commands follow a script instead of contacting
// MEGA. Only tests and scripts/seed-demo use it.
package megatest

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// waitLimit ends a test that waits for something that does not happen.
const waitLimit = 15 * time.Second

// program is the path of the built fake.
var program string

// Main builds the fake and runs the tests of a package. Call it from TestMain.
func Main(m *testing.M) {
	directory, err := os.MkdirTemp("", "fakemega")
	if err != nil {
		panic(err)
	}
	program = filepath.Join(directory, "fakemega"+executableSuffix())
	output, err := exec.Command("go", "build", "-o", program, "github.com/yexca/recordtree/internal/mega/megatest/fakemega").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "build the fake MEGAcmd: %v\n%s", err, output)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(directory)
	os.Exit(code)
}

func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// verbs are the installed commands.
var verbs = []string{"get", "whoami", "login", "logout", "transfers"}

// Fake is a folder with fake MEGAcmd commands.
type Fake struct {
	Dir string
	t   testing.TB
}

// Install creates the commands the way MEGAcmd installs them: programs, except on Windows, where
// they are batch files next to MEGAclient.exe.
func Install(t testing.TB) *Fake {
	t.Helper()
	fake := &Fake{Dir: t.TempDir(), t: t}
	if runtime.GOOS == "windows" {
		fake.AddProgram("MEGAclient")
		for _, verb := range verbs {
			fake.AddBatch("mega-"+verb+".bat", "@echo off\r\n\"%~dp0MEGAclient.exe\" "+verb+" %*\r\n")
		}
	} else {
		for _, verb := range verbs {
			fake.AddProgram("mega-" + verb)
		}
	}
	fake.SetScript(Script{Whoami: Reply{Stdout: "Account: test\n"}})
	return fake
}

// AddProgram adds the fake as a program with the given name and returns its path.
func (f *Fake) AddProgram(name string) string {
	f.t.Helper()
	path := filepath.Join(f.Dir, name+executableSuffix())
	if runtime.GOOS != "windows" {
		// Running a file that was just written can fail with "text file busy".
		if err := os.Symlink(program, path); err != nil {
			f.t.Fatal(err)
		}
		return path
	}
	data, err := os.ReadFile(program)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o777); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// AddBatch adds a batch file and returns its path.
func (f *Fake) AddBatch(name, text string) string {
	f.t.Helper()
	path := filepath.Join(f.Dir, name)
	if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// AddChildren adds the programs that Reply.Child starts.
func (f *Fake) AddChildren() {
	f.t.Helper()
	f.AddProgram(serverName)
	if runtime.GOOS == "windows" {
		f.AddProgram("mega-get")
	}
}

// Remove deletes a command, such as "mega-transfers".
func (f *Fake) Remove(name string) {
	f.t.Helper()
	if runtime.GOOS == "windows" {
		name += ".bat"
	}
	if err := os.Remove(filepath.Join(f.Dir, name)); err != nil {
		f.t.Fatal(err)
	}
}

// Command returns the path to configure for a command, such as "mega-get".
func (f *Fake) Command(name string) string {
	return filepath.Join(f.Dir, name)
}

// SetScript replaces what the commands do.
func (f *Fake) SetScript(script Script) {
	f.t.Helper()
	data, err := json.Marshal(script)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.Dir, ScriptFile), data, 0o666); err != nil {
		f.t.Fatal(err)
	}
}

// Calls returns the verb and arguments of every command that ran since the last call of Calls.
func (f *Fake) Calls() [][]string {
	f.t.Helper()
	path := filepath.Join(f.Dir, callsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var calls [][]string
	for line := range strings.Lines(string(data)) {
		var one call
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			f.t.Fatal(err)
		}
		calls = append(calls, append([]string{one.Verb}, one.Arguments...))
	}
	if err := os.Remove(path); err != nil {
		f.t.Fatal(err)
	}
	return calls
}

// Links returns the links that mega-get was asked for since the last call of Calls or Links.
func (f *Fake) Links() []string {
	f.t.Helper()
	var links []string
	for _, call := range f.Calls() {
		if call[0] == "get" {
			links = append(links, positional(call[1:])[0])
		}
	}
	return links
}

// Gate is where fake commands wait for the test.
type Gate struct {
	t        testing.TB
	address  string
	visitors chan *Visitor
}

// NewGate opens a gate for the length of a test.
func NewGate(t testing.TB) *Gate {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gate := &Gate{t: t, address: listener.Addr().String(), visitors: make(chan *Visitor, 16)}
	t.Cleanup(func() { listener.Close() })
	// Accepting at once keeps a process that ends before the test looks at it.
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			name, err := bufio.NewReader(connection).ReadString('\n')
			if err != nil {
				connection.Close()
				continue
			}
			t.Cleanup(func() { connection.Close() })
			gate.visitors <- &Visitor{Name: strings.TrimSpace(name), t: t, connection: connection}
		}
	}()
	return gate
}

// Address returns the value for Reply.Gate.
func (g *Gate) Address() string { return g.address }

// Arrive waits for the next process at the gate.
func (g *Gate) Arrive() *Visitor {
	g.t.Helper()
	select {
	case visitor := <-g.visitors:
		return visitor
	case <-time.After(waitLimit):
		g.t.Fatal("no command came to the gate")
		return nil
	}
}

// Visitor is a process that waits at a gate.
type Visitor struct {
	Name       string // The verb of a command, Helper, or Server.
	t          testing.TB
	connection net.Conn
}

// Release lets the process go on.
func (v *Visitor) Release() { v.connection.Close() }

// Ends reports whether the process ends within a time without being released.
func (v *Visitor) Ends(within time.Duration) bool {
	v.t.Helper()
	v.connection.SetReadDeadline(time.Now().Add(within))
	_, err := v.connection.Read(make([]byte, 1))
	if err == nil {
		v.t.Fatal("unexpected data from a fake command")
	}
	timeout, ok := errors.AsType[net.Error](err)
	return !ok || !timeout.Timeout() // The connection of an ended process is closed or reset.
}
