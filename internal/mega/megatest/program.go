package megatest

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ScriptFile is the name of the file next to the commands that holds the Script.
const ScriptFile = "script.json"

const (
	callsFile  = "calls.jsonl"
	serverFile = "server.txt" // Address of a TransferServer.
	serverName = "MEGAcmdServer"
)

// Script says what the fake commands do. A command without an entry succeeds silently.
type Script struct {
	Whoami    Reply            `json:"whoami"`
	Login     Reply            `json:"login"`
	Logout    Reply            `json:"logout"`
	Transfers Reply            `json:"transfers"`
	Get       map[string]Reply `json:"get"` // By link.
}

// Reply is what one command does, in the order of the fields.
type Reply struct {
	Stdout string `json:"stdout"`
	Pause  bool   `json:"pause"` // Waits, so that readers get the two streams in this order.
	Stderr string `json:"stderr"`
	Raw    []byte `json:"raw"`   // More standard output, which need not be UTF-8.
	Child  string `json:"child"` // Starts a process that holds the gate: Helper or Server.
	Gate   string `json:"gate"`  // Address of a Gate.
	Hold   bool   `json:"hold"`  // Waits at the gate until the test releases the command.
	Exit   int    `json:"exit"`
}

// The kinds of processes a command can start.
const (
	Helper = "helper" // An ordinary child process.
	Server = "server" // MEGAcmd's server, which outlives the command.
)

// call is one line of the calls file.
type call struct {
	Verb      string   `json:"verb"`
	Arguments []string `json:"arguments"`
}

// Program is the main function of the fake. It runs as mega-get and the other commands, as
// MEGAclient with the verb as its first argument, and as the child process of a command.
func Program() {
	directory := filepath.Dir(os.Args[0])
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	arguments := os.Args[1:]
	if len(arguments) == 3 && arguments[0] == "child" {
		check(waitAt(arguments[2], arguments[1]))
		return
	}
	verb := strings.TrimPrefix(name, "mega-")
	if name == "MEGAclient" {
		verb, arguments = arguments[0], arguments[1:]
	}

	line, err := json.Marshal(call{verb, arguments})
	check(err)
	line = append(line, '\n')
	calls, err := os.OpenFile(filepath.Join(directory, callsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	check(err)
	_, err = calls.Write(line)
	check(err)
	check(calls.Close())
	if address, err := os.ReadFile(filepath.Join(directory, serverFile)); err == nil {
		askServer(string(address), line) // Returns when the script decides.
	}

	reply := readReply(directory, verb, arguments)
	os.Stdout.WriteString(reply.Stdout)
	if reply.Pause {
		time.Sleep(200 * time.Millisecond)
	}
	os.Stderr.WriteString(reply.Stderr)
	os.Stdout.Write(reply.Raw)
	if reply.Child != "" {
		child := filepath.Join(directory, "mega-get")
		if reply.Child == Server {
			child = filepath.Join(directory, serverName)
		}
		command := exec.Command(child+filepath.Ext(os.Args[0]), "child", reply.Child, reply.Gate)
		command.Stdout, command.Stderr = os.Stdout, os.Stderr // Inherited, as the real server does.
		if reply.Child == Server {
			detach(command)
		}
		check(command.Start())
	}
	if reply.Hold {
		check(waitAt(reply.Gate, verb))
	}
	os.Exit(reply.Exit)
}

func readReply(directory, verb string, arguments []string) Reply {
	data, err := os.ReadFile(filepath.Join(directory, ScriptFile))
	check(err)
	var script Script
	check(json.Unmarshal(data, &script))
	switch verb {
	case "whoami":
		return script.Whoami
	case "login":
		return script.Login
	case "logout":
		return script.Logout
	case "transfers":
		return script.Transfers
	case "get":
		return script.Get[positional(arguments)[0]]
	default:
		check(fmt.Errorf("unknown verb %q", verb))
		return Reply{}
	}
}

// positional returns the arguments that are not options, as MEGAcmd reads them: the ones after "--",
// and before it those without a "-" in front.
func positional(arguments []string) []string {
	var words []string
	for i, argument := range arguments {
		if argument == "--" {
			return append(words, arguments[i+1:]...)
		}
		if !strings.HasPrefix(argument, "-") {
			words = append(words, argument)
		}
	}
	return words
}

// askServer sends a command to a server, prints its answers, and exits when the command is done.
func askServer(address string, command []byte) {
	connection, err := net.Dial("tcp", address)
	check(err)
	defer connection.Close()
	_, err = connection.Write(command)
	check(err)
	for reader := bufio.NewReader(connection); ; {
		line, err := reader.ReadBytes('\n')
		check(err)
		var answer response
		check(json.Unmarshal(line, &answer))
		if answer.Script {
			return
		}
		os.Stdout.WriteString(answer.Stdout)
		os.Stderr.WriteString(answer.Stderr)
		if answer.Exit != nil {
			os.Exit(*answer.Exit)
		}
	}
}

// waitAt reports to a gate and returns when the test releases the process.
func waitAt(address, name string) error {
	connection, err := net.Dial("tcp", address)
	if err != nil {
		return err
	}
	defer connection.Close()
	if _, err := fmt.Fprintln(connection, name); err != nil {
		return err
	}
	connection.Read(make([]byte, 1)) // Ends when the test closes the connection.
	return nil
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake MEGAcmd:", err)
		os.Exit(99)
	}
}
