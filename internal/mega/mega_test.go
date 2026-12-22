package mega

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

const testLink = "https://example.invalid/file"

func TestMain(m *testing.M) { megatest.Main(m) }

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

// must returns the value of a call that must succeed.
func must[T any](t testing.TB) func(value T, err error) T {
	return func(value T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

// wantError fails unless err is of type E, contains text, and does not contain "secret".
func wantError[E error](t testing.TB, err error, text string) {
	t.Helper()
	if _, ok := errors.AsType[E](err); !ok || !strings.Contains(err.Error(), text) {
		t.Errorf("got error %T %v, want %T containing %q", err, err, *new(E), text)
	} else if strings.Contains(err.Error(), "secret") {
		t.Errorf("error %q contains the argument", err)
	}
}

func TestCommandsReachMEGAcmdWithTheirArguments(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	result := must[domain.MegaCommandResult](t)
	// Characters that cmd.exe interprets in a batch file.
	link := "https://example.invalid/file/%PATH%&echo^<id>|#<key>"
	password := `a%PATH%&"^|b`
	outputDir := filepath.Join(t.TempDir(), "with space & 100%")

	login := must[domain.MegaLoginStatus](t)(CheckLogin(t.Context(), fake.Command("mega-whoami")))
	equal(t, "login status", login, domain.MegaLoginStatus{LoggedIn: true, Message: "Account: test\n"})
	result(Login(t.Context(), fake.Command("mega-login"), "user@example.com", password, "123456"))
	result(Login(t.Context(), fake.Command("mega-login"), "user@example.com", "plain", ""))
	result(Logout(t.Context(), fake.Command("mega-logout")))
	result(Get(t.Context(), fake.Command("mega-get"), link, outputDir, nil))
	// Older links separate their parts with "!".
	result(Get(t.Context(), fake.Command("mega-get"), "https://example.invalid/#!id!key", outputDir, func(string) {}))

	equal(t, "calls", fake.Calls(), [][]string{
		{"whoami"},
		{"login", "user@example.com", password, "--auth-code=123456"},
		{"login", "user@example.com", "plain"},
		{"logout"},
		{"get", link, outputDir},
		{"get", "https://example.invalid/#!id!key", outputDir},
	})
}

func TestFailedCommandReportsItsOutput(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	fake.SetScript(megatest.Script{
		Whoami: megatest.Reply{Stdout: strings.Repeat("é", 5000), Exit: 57},
		Logout: megatest.Reply{Exit: 3},
		Get:    map[string]megatest.Reply{testLink: {Stdout: "bad\n", Stderr: "failed\n", Exit: 1}},
	})

	login := must[domain.MegaLoginStatus](t)(CheckLogin(t.Context(), fake.Command("mega-whoami")))
	equal(t, "logged in", login.LoggedIn, false)
	equal(t, "exit code", login.ExitCode, int64(57))
	equal(t, "message", login.Message, strings.Repeat("é", outputLimit-15)+"...<truncated>")

	result := must[domain.MegaCommandResult](t)(Get(t.Context(), fake.Command("mega-get"), testLink, t.TempDir(), nil))
	equal(t, "result", result, domain.MegaCommandResult{ExitCode: 1, Stdout: "bad\n", Stderr: "failed\n"})
	equal(t, "combined", CombineOutput(result), "bad\n\nfailed\n")

	fake.SetScript(megatest.Script{Whoami: megatest.Reply{Exit: 3}})
	login = must[domain.MegaLoginStatus](t)(CheckLogin(t.Context(), fake.Command("mega-whoami")))
	equal(t, "silent message", login.Message, "exit_code=3")
}

func TestLoginResultHidesThePassword(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	const password = "synthetic-pass-word"
	// The password starts before the end of the shortened text and ends after what is kept of it.
	padding := strings.Repeat("x", outputLimit-20)
	fake.SetScript(megatest.Script{Login: megatest.Reply{
		Stdout: padding + password + strings.Repeat("y", 100), Stderr: "cannot use " + password, Exit: 1,
	}})
	result := must[domain.MegaCommandResult](t)(Login(t.Context(), fake.Command("mega-login"), "user@example.com", password, ""))
	equal(t, "stdout", result.Stdout, padding+"<reda...<truncated>")
	equal(t, "stderr", result.Stderr, "cannot use <redacted>")
}

func TestGetStreamsOutput(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	long := strings.Repeat("x", 64*1024)
	fake.SetScript(megatest.Script{Get: map[string]megatest.Reply{
		testLink: {Stdout: "downloading 图书\r100%\r\ndone", Stderr: "warning\n", Raw: []byte{' ', 0xe4, 0xbd}},
		"long":   {Stdout: long + "\r100%\n"},
	}})
	var chunks []string
	collect := func(chunk string) { chunks = append(chunks, chunk) }

	result := must[domain.MegaCommandResult](t)(Get(t.Context(), fake.Command("mega-get"), testLink, t.TempDir(), collect))
	equal(t, "result", result, domain.MegaCommandResult{Stdout: "downloading 图书\n100%\ndone \ufffd", Stderr: "warning\n"})
	// The order of the two outputs is not known.
	chunks = slices.DeleteFunc(chunks, func(chunk string) bool { return chunk == "warning\n" })
	equal(t, "chunks", chunks, []string{"downloading 图书\n", "100%\n", "done \ufffd"})

	chunks = nil
	result = must[domain.MegaCommandResult](t)(Get(t.Context(), fake.Command("mega-get"), "long", t.TempDir(), collect))
	equal(t, "text", strings.Join(chunks, ""), long+"\n100%\n")
	equal(t, "number of chunks", len(chunks), 16+2)
	for _, chunk := range chunks {
		if length := utf8.RuneCountInString(chunk); length > chunkLimit {
			t.Errorf("chunk of %d characters", length)
		}
	}
	equal(t, "summary", result.Stdout, long[:outputLimit-15]+"...<truncated>")
}

func TestTextStreamDecodesAnyDivisionOfTheBytes(t *testing.T) {
	// The results are those of Python's text mode with errors="replace".
	for input, want := range map[string][]string{
		"":                                 nil,
		"a\nb":                             {"a\n", "b"},
		"a\r\nb\rc\r\r\n\nd":               {"a\n", "b\n", "c\n", "\n", "\n", "d"},
		"é图😀\n":                            {"é图😀\n"},
		"\xe4\xbdA\xe4\xbd":                {"\ufffdA\ufffd"},
		"\xf0\x80\x80A\xff\xfe":            {"\ufffd\ufffd\ufffdA\ufffd\ufffd"},
		"\xed\xa0\x80\xf0\x9f\x98\r\n\xc3": {"\ufffd\ufffd\ufffd\ufffd\n", "\ufffd"},
	} {
		for size := 1; size <= len(input)+1; size++ {
			var chunks []string
			stream := textStream{forward: func(chunk string) { chunks = append(chunks, chunk) }, keep: 3}
			for part := range slices.Chunk([]byte(input), size) {
				stream.Write(part)
			}
			stream.finish()
			if !slices.Equal(chunks, want) {
				t.Errorf("%q in parts of %d bytes: got %q, want %q", input, size, chunks, want)
			}
			text := []rune(strings.Join(want, ""))
			equal(t, "kept", string(stream.kept), string(text[:min(3, len(text))]))
		}
	}
}

func TestGetRefusesLinksThatChangeTheCommand(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	for link, message := range map[string]string{
		`https://example.invalid/secret" other-folder --password=`: "double quote",
		`"`:            "double quote",
		"--secret":     "hyphen",
		" -secret=1":   "hyphen",
		"-\u00a0x":     "hyphen",
		"\t--secret\n": "hyphen",
	} {
		_, err := Get(t.Context(), fake.Command("mega-get"), link, t.TempDir(), nil)
		wantError[*domain.ValidationError](t, err, message)
	}
	equal(t, "calls", fake.Calls(), [][]string(nil))
}

func TestWindowsCommand(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	client := fake.AddBatch("MEGAclient.exe", "")
	unsafeArguments := []string{"https://example.invalid/file/%PATH%&echo^<id>|#<key>", `"`, "\n"}
	other := t.TempDir() // Without MEGAclient.exe.

	t.Run("runs the client of a MEGAcmd wrapper", func(t *testing.T) {
		for name, verb := range map[string]string{
			"mega-get.bat": "get", "mega-whoami.BAT": "whoami", "Mega-Login.bat": "login", "mega-logout.bat. ": "logout",
		} {
			path, arguments, err := windowsCommand(filepath.Join(fake.Dir, name), unsafeArguments)
			equal(t, "program", path, client)
			equal(t, "arguments", arguments, append([]string{verb}, unsafeArguments...))
			equal(t, "error", err, nil)
		}
	})
	t.Run("leaves programs alone", func(t *testing.T) {
		for _, name := range []string{"mega-get.exe", "mega-get", "MEGAclient.exe"} {
			path, arguments, err := windowsCommand(filepath.Join(fake.Dir, name), unsafeArguments)
			equal(t, "program", path, filepath.Join(fake.Dir, name))
			equal(t, "arguments", arguments, unsafeArguments)
			equal(t, "error", err, nil)
		}
	})
	t.Run("refuses unsafe arguments for other batch files", func(t *testing.T) {
		for _, path := range []string{
			filepath.Join(other, "mega-get.bat"), filepath.Join(fake.Dir, "mega-get.cmd"),
			filepath.Join(fake.Dir, "custom.BAT"), filepath.Join(fake.Dir, "custom.bat. "),
		} {
			for _, char := range []string{"&", "|", "<", ">", "^", "%PATH%", "\n", `"`, "\x00"} {
				_, _, err := windowsCommand(path, []string{"safe", "secret" + char})
				wantError[*domain.ExternalToolError](t, err, "cmd.exe")
			}
			arguments := []string{"https://example.invalid/#!id!key", `C:\with space`}
			program, got, err := windowsCommand(path, arguments)
			equal(t, "program", program, path)
			equal(t, "arguments", got, arguments)
			equal(t, "error", err, nil)
		}
	})
}

func TestFindExecutable(t *testing.T) {
	fake := megatest.Install(t)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".bat"
	}
	want := fake.Command("mega-get") + suffix
	find := func(t *testing.T, configured, want string) {
		t.Helper()
		got, err := FindExecutable(configured)
		if err != nil || !sameFile(t, got, want) || !filepath.IsAbs(got) {
			t.Errorf("%s: got %q, %v, want %q", configured, got, err, want)
		}
	}

	find(t, want, want)
	find(t, fake.Command("mega-get"), want)
	_, err := FindExecutable(filepath.Join(fake.Dir, "missing"))
	wantError[*domain.ExternalToolError](t, err, "MEGAcmd executable not found: "+filepath.Join(fake.Dir, "missing"))

	plain := fake.AddBatch("not-executable", "")
	find(t, plain, plain)

	t.Run("on PATH", func(t *testing.T) {
		t.Setenv("PATH", fake.Dir)
		find(t, "mega-get", want)
	})
	t.Run("in the working directory", func(t *testing.T) {
		t.Chdir(fake.Dir)
		tool := fake.AddBatch("recordtree-test-tool"+suffix, "") // MEGAcmd may be on PATH.
		find(t, "recordtree-test-tool"+suffix, tool)
	})
	t.Run("in the home directory", func(t *testing.T) {
		t.Setenv("HOME", fake.Dir)
		t.Setenv("USERPROFILE", fake.Dir)
		find(t, "~/mega-get"+suffix, want)
	})
}

func sameFile(t *testing.T, a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if err := errors.Join(errA, errB); err != nil {
		t.Error(err)
		return false
	}
	return os.SameFile(infoA, infoB)
}

func TestCommandThatDoesNotStartIsAFailedCommand(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	program := fake.AddBatch("broken.exe", "not a program")
	result := must[domain.MegaCommandResult](t)(Get(t.Context(), program, "https://example.invalid/secret", t.TempDir(), nil))
	if result.ExitCode != 1 || result.Stdout != "" || !strings.Contains(result.Stderr, "broken.exe") || strings.Contains(result.Stderr, "secret") {
		t.Errorf("got %+v", result)
	}
}

func TestCommandTimesOut(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	gate := megatest.NewGate(t)
	fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stdout: "waiting\n", Gate: gate.Address(), Hold: true}})
	// Long enough for the command to start and write on a busy machine.
	result := must[domain.MegaCommandResult](t)(run(t.Context(), invocation{executable: fake.Command("mega-whoami"), timeout: 5 * time.Second}))
	equal(t, "result", result, domain.MegaCommandResult{ExitCode: 1, Stdout: "waiting\n", Stderr: "Command timed out after 5 seconds."})
	if !gate.Arrive().Ends(5 * time.Second) {
		t.Error("the command still runs")
	}
}

func TestCancellationStopsTheCommandAndItsChildren(t *testing.T) {
	t.Parallel()
	for _, child := range []string{megatest.Helper, megatest.Server} {
		t.Run(child, func(t *testing.T) {
			t.Parallel()
			fake := megatest.Install(t)
			fake.AddChildren()
			gate := megatest.NewGate(t)
			fake.SetScript(megatest.Script{Get: map[string]megatest.Reply{
				testLink: {Child: child, Gate: gate.Address(), Hold: true},
			}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finished := make(chan error)
			go func() {
				_, err := Get(ctx, fake.Command("mega-get"), testLink, fake.Dir, nil)
				finished <- err
			}()
			visitors := map[string]*megatest.Visitor{}
			for range 2 {
				visitor := gate.Arrive()
				visitors[visitor.Name] = visitor
			}
			cancel()
			if err := <-finished; !errors.Is(err, context.Canceled) {
				t.Errorf("got %v", err)
			}
			if !visitors["get"].Ends(5 * time.Second) {
				t.Error("the command still runs")
			}
			if child == megatest.Helper && !visitors[child].Ends(5*time.Second) {
				t.Error("the child process still runs")
			}
			if child == megatest.Server {
				if visitors[child].Ends(300 * time.Millisecond) {
					t.Error("MEGAcmd's server was stopped, but other downloads use it")
				}
				stopServer(visitors[child])
			}
		})
	}
}

func TestCommandEndsBeforeTheServerItStarted(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	fake.AddChildren()
	gate := megatest.NewGate(t)
	fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stdout: "started\n", Child: megatest.Server, Gate: gate.Address()}})
	login := must[domain.MegaLoginStatus](t)(CheckLogin(t.Context(), fake.Command("mega-whoami")))
	equal(t, "login status", login, domain.MegaLoginStatus{LoggedIn: true, Message: "started\n"})
	server := gate.Arrive()
	if server.Ends(300 * time.Millisecond) {
		t.Error("MEGAcmd's server was stopped with the command that started it")
	}
	stopServer(server)
}

// stopServer waits for the end of the fake server, so its program can be deleted.
func stopServer(server *megatest.Visitor) {
	server.Release()
	time.Sleep(200 * time.Millisecond)
}

func TestCancelledContextStartsNothing(t *testing.T) {
	t.Parallel()
	fake := megatest.Install(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Get(ctx, fake.Command("mega-get"), testLink, fake.Dir, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	equal(t, "calls", fake.Calls(), [][]string(nil))
}
