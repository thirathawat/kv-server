package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// testTimeout is only reached if something hangs, so it leaves room for slow machines.
const testTimeout = time.Minute

// runServer is the environment variable that makes the test binary run as the server.
const runServer = "KV_SERVER_TEST_MAIN"

// TestMain lets the test binary run as the server, so that tests can start and
// signal a real process.
func TestMain(m *testing.M) {
	if os.Getenv(runServer) != "" {
		main()
		return
	}
	if err := os.Unsetenv("KV_SERVER_PASSWORD"); err != nil { // Most tests don't log in.
		panic(err)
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
func startProcess(t *testing.T, dir string) *process {
	t.Helper()
	return start(t, serverCommand("-listen", "127.0.0.1:0", "-dir", dir))
}

// startWithLimit is like startProcess, and sets a resource limit for the server with
// options of the ulimit shell command.
func startWithLimit(t *testing.T, dir, limit string) *process {
	t.Helper()
	command := serverCommand("-listen", "127.0.0.1:0", "-dir", dir)
	command.Args = append([]string{"sh", "-c", "ulimit " + limit + ` && exec "$0" "$@"`}, command.Args...)
	command.Path = "/bin/sh"
	return start(t, command)
}

func start(t *testing.T, command *exec.Cmd) *process {
	t.Helper()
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
			p := startProcess(t, t.TempDir())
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
	p := startProcess(t, t.TempDir())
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

func TestDataSurvivesKill(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := startProcess(t, dir)
	const confirmed = 200
	for i := 1; i <= confirmed; i++ {
		if got, want := p.do(t, "*2\r\n$4\r\nINCR\r\n$1\r\nn\r\n"), fmt.Sprintf(":%d\r\n", i); got != want {
			t.Fatalf("INCR = %q, want %q", got, want)
		}
	}
	if err := p.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err == nil {
		t.Fatal("server exited with status 0 after SIGKILL")
	}
	p = startProcess(t, dir)
	if got, want := p.do(t, "*2\r\n$4\r\nINCR\r\n$1\r\nn\r\n"), fmt.Sprintf(":%d\r\n", confirmed+1); got != want {
		t.Errorf("INCR after a restart = %q, want %q", got, want)
	}
}

func TestFailedWriteStopsServer(t *testing.T) {
	t.Parallel()
	// With a limit of at most 1,024 bytes per file, large writes fail as on a full disk.
	p := startWithLimit(t, t.TempDir(), "-f 1")
	value := strings.Repeat("x", 4096)
	if got := p.do(t, fmt.Sprintf("*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$%d\r\n%s\r\n", len(value), value)); !strings.HasPrefix(got, "-ERR can't save") {
		t.Errorf("SET on a full disk = %q, want an error", got)
	}
	timeout := time.AfterFunc(testTimeout, func() {
		if err := p.Process.Kill(); err != nil {
			t.Error(err)
		}
	})
	defer timeout.Stop()
	if err := p.Wait(); p.ProcessState.ExitCode() != 1 {
		t.Errorf("server exit after a failed write = %v, want status 1", err)
	}
}

func TestManyClientsDoNotStopServer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := startWithLimit(t, dir, "-n 64") // At most 64 open files, which include connections.
	connect := func() net.Conn {
		conn, err := net.Dial("tcp", p.addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		if err := conn.SetDeadline(time.Now().Add(testTimeout)); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	writer := connect()
	var last net.Conn
	for range 100 {
		last = connect()
	}
	if reply, err := bufio.NewReader(last).ReadString('\n'); reply != "-ERR max number of clients reached\r\n" {
		t.Errorf("reply to one client too many = %q, %v, want an error", reply, err)
	}

	// The server needs more files to compact the journal.
	replies := bufio.NewReader(writer)
	value := strings.Repeat("x", 1<<20)
	for range 65 {
		if _, err := fmt.Fprintf(writer, "*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$%d\r\n%s\r\n", len(value), value); err != nil {
			t.Fatal(err)
		}
		if reply, err := replies.ReadString('\n'); reply != "+OK\r\n" {
			t.Fatalf("SET = %q, %v, want +OK", reply, err)
		}
	}
	snapshot := filepath.Join(dir, "snapshot-2")
	for deadline := time.Now().Add(testTimeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(snapshot); err == nil {
			break
		}
	}
	if _, err := os.Stat(snapshot); err != nil {
		t.Errorf("no snapshot while many clients are connected: %v", err)
	}
	if _, err := io.WriteString(writer, "*1\r\n$4\r\nPING\r\n"); err != nil {
		t.Fatal(err)
	}
	if reply, err := replies.ReadString('\n'); reply != "+PONG\r\n" {
		t.Errorf("PING = %q, %v, want +PONG", reply, err)
	}
}

func TestClientCanConnectAfterOthersLeave(t *testing.T) {
	t.Parallel()
	p := startWithLimit(t, t.TempDir(), "-n 40")
	for range 50 { // More than the server accepts at the same time.
		var reply string
		for deadline := time.Now().Add(testTimeout); reply != "+PONG\r\n" && time.Now().Before(deadline); {
			reply = p.do(t, "*1\r\n$4\r\nPING\r\n") // The server can take a moment to notice who left.
		}
		if reply != "+PONG\r\n" {
			t.Fatalf("PING = %q, want +PONG", reply)
		}
	}
}

func TestTooFewFilesForClients(t *testing.T) {
	t.Parallel()
	p := startWithLimit(t, t.TempDir(), "-n 32")
	if err := p.Wait(); p.ProcessState.ExitCode() != 1 {
		t.Errorf("server exit with a limit of 32 open files = %v, want status 1", err)
	}
}

func TestSecondServerOnSameDirectoryFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	startProcess(t, dir)
	command := serverCommand("-listen", "127.0.0.1:0", "-dir", dir)
	output, err := command.CombinedOutput()
	if command.ProcessState.ExitCode() != 1 || !strings.Contains(string(output), "in use") {
		t.Errorf("second server = %v, %q, want status 1 and the reason", err, output)
	}
}

func TestPasswordFromEnvironment(t *testing.T) {
	t.Setenv("KV_SERVER_PASSWORD", "secret")
	p := startProcess(t, t.TempDir())
	if got := p.do(t, "*1\r\n$4\r\nPING\r\n"); !strings.HasPrefix(got, "-NOAUTH ") {
		t.Errorf("PING without login = %q, want NOAUTH", got)
	}
	if got := p.do(t, "*2\r\n$4\r\nAUTH\r\n$6\r\nsecret\r\n"); got != "+OK\r\n" {
		t.Errorf("AUTH = %q, want +OK", got)
	}

	t.Setenv("KV_SERVER_PASSWORD", "")
	command := serverCommand("-listen", "127.0.0.1:0", "-dir", t.TempDir())
	output, err := command.CombinedOutput()
	if command.ProcessState.ExitCode() != 2 || !strings.Contains(string(output), "KV_SERVER_PASSWORD") {
		t.Errorf("server with an empty password = %v, %q, want status 2 and the reason", err, output)
	}
}

func TestInvalidArguments(t *testing.T) {
	t.Parallel()
	for _, arguments := range [][]string{{"-nosuch"}, {"extra"}, {"-sync", "sometimes"}} {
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
	for _, want := range []string{"-listen host:port", "everysec", "always", "no"} {
		if !strings.Contains(string(output), want) {
			t.Errorf("output = %q, want %q", output, want)
		}
	}
}
