package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	testTimeout = 10 * time.Second
	runServer   = "KV_SERVER_TEST_MAIN" // Environment variable that makes the test binary run as the server.
)

// TestMain lets the test binary run as the server, so that tests can start and
// signal a real process.
func TestMain(m *testing.M) {
	if os.Getenv(runServer) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func serverCommand(arguments ...string) *exec.Cmd {
	command := exec.Command(os.Args[0], arguments...)
	command.Env = append(os.Environ(), runServer+"=1")
	return command
}

type process struct {
	*exec.Cmd
	addr string
}

// startProcess runs the server on a free port and waits until it accepts clients.
func startProcess(t *testing.T) *process {
	t.Helper()
	command := serverCommand("-listen", "127.0.0.1:0")
	stderr, err := command.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if command.ProcessState != nil {
			return
		}
		if err := command.Process.Kill(); err != nil {
			t.Error(err)
		}
		if err := command.Wait(); command.ProcessState == nil {
			t.Error(err)
		}
	})
	log := bufio.NewReader(stderr)
	for {
		line, err := log.ReadString('\n')
		if err != nil {
			t.Fatalf("server stopped before it was ready: %v", err)
		}
		if _, address, ok := strings.Cut(strings.TrimSpace(line), "address="); ok {
			return &process{Cmd: command, addr: address}
		}
	}
}

// do sends an encoded request and returns the first line of the reply.
func (p *process) do(t *testing.T, request string) string {
	t.Helper()
	conn, err := net.Dial("tcp", p.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func TestServerStopsOnSignal(t *testing.T) {
	for _, signal := range []os.Signal{syscall.SIGTERM, os.Interrupt} {
		t.Run(signal.String(), func(t *testing.T) {
			t.Parallel()
			p := startProcess(t)
			if got := p.do(t, "*1\r\n$4\r\nPING\r\n"); got != "+PONG\r\n" {
				t.Errorf("PING = %q, want +PONG", got)
			}
			if err := p.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			if err := p.Wait(); err != nil {
				t.Errorf("server exit = %v, want status 0", err)
			}
		})
	}
}

func TestServerRemovesUnusedExpiredKeys(t *testing.T) {
	t.Parallel()
	p := startProcess(t)
	if got := p.do(t, "*5\r\n$3\r\nSET\r\n$1\r\nk\r\n$1\r\nv\r\n$2\r\nPX\r\n$1\r\n1\r\n"); got != "+OK\r\n" {
		t.Fatalf("SET = %q, want +OK", got)
	}
	size := ""
	for deadline := time.Now().Add(testTimeout); size != ":0\r\n" && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		size = p.do(t, "*1\r\n$6\r\nDBSIZE\r\n") // Counts expired keys that the server still holds.
	}
	if size != ":0\r\n" {
		t.Errorf("DBSIZE after the only key expired = %q, want :0", size)
	}
}

func TestInvalidArguments(t *testing.T) {
	t.Parallel()
	for _, arguments := range [][]string{{"-nosuch"}, {"extra"}} {
		command := serverCommand(arguments...)
		output, err := command.CombinedOutput()
		if command.ProcessState.ExitCode() != 2 {
			t.Errorf("exit with arguments %q = %v, want status 2", arguments, err)
		}
		if !strings.HasPrefix(string(output), "kv-server: ") {
			t.Errorf("output with arguments %q = %q, want the reason", arguments, output)
		}
	}
}

func TestHelpDescribesFlags(t *testing.T) {
	t.Parallel()
	command := serverCommand("-help")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Errorf("exit = %v, want status 0", err)
	}
	if !strings.Contains(string(output), "-listen host:port") {
		t.Errorf("output = %q, want the flags", output)
	}
}
