package megatest

import (
	"encoding/json/v2"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	scriptFile = "script.json"
	callsFile  = "calls.jsonl"
	serverName = "MEGAcmdServer"
)

// Script says what the fake commands do. A command without an entry succeeds silently.
type Script struct {
	Whoami Reply            `json:"whoami"`
	Login  Reply            `json:"login"`
	Logout Reply            `json:"logout"`
	Get    map[string]Reply `json:"get"` // By link.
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
	calls, err := os.OpenFile(filepath.Join(directory, callsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	check(err)
	_, err = calls.Write(append(line, '\n'))
	check(err)
	check(calls.Close())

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
	data, err := os.ReadFile(filepath.Join(directory, scriptFile))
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
	case "get":
		return script.Get[arguments[0]]
	default:
		check(fmt.Errorf("unknown verb %q", verb))
		return Reply{}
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
