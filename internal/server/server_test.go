package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

const testTimeout = 10 * time.Second

// startServer serves an empty store until the test ends and returns its address.
func startServer(t *testing.T) string {
	t.Helper()
	addr, _ := startStoppableServer(t)
	return addr
}

// startStoppableServer is like startServer, and also returns a function that
// stops the server and waits until Serve returns.
func startStoppableServer(t *testing.T) (addr string, stop func() error) {
	t.Helper()
	listener := listen(t)
	return listener.Addr().String(), serve(t, listener)
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return listener
}

// serve runs a server on listener until the test ends or calls stop, which
// returns the result of Serve.
func serve(t *testing.T, listener net.Listener) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- New(store.New(), slog.New(slog.DiscardHandler)).Serve(ctx, listener)
		close(served)
	}()
	stop = func() error {
		cancel()
		return <-served
	}
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("Serve() error = %v", err)
		}
	})
	return stop
}

type testClient struct {
	net.Conn
	replies *bufio.Reader
}

func dial(t *testing.T, addr string) *testClient {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	return &testClient{Conn: conn, replies: bufio.NewReader(conn)}
}

func (c *testClient) send(t *testing.T, input string) {
	t.Helper()
	if _, err := io.WriteString(c, input); err != nil {
		t.Fatal(err)
	}
}

// do sends one request and returns its encoded reply.
func (c *testClient) do(t *testing.T, arguments ...string) string {
	t.Helper()
	c.send(t, request(arguments...))
	return c.readReply(t)
}

func (c *testClient) readReply(t *testing.T) string {
	t.Helper()
	line, err := c.replies.ReadString('\n')
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	length, err := strconv.Atoi(strings.TrimSpace(line[1:]))
	switch {
	case line[0] == '$' && err == nil && length >= 0:
		value := make([]byte, length+len("\r\n"))
		if _, err := io.ReadFull(c.replies, value); err != nil {
			t.Fatalf("read reply: %v", err)
		}
		return line + string(value)
	case line[0] == '*' && err == nil:
		for range length {
			line += c.readReply(t)
		}
	}
	return line
}

func request(arguments ...string) string {
	values := make(resp.Array, len(arguments))
	for i, argument := range arguments {
		values[i] = resp.BulkString(argument)
	}
	return string(values.AppendTo(nil))
}

// exchange is a request and its expected encoded reply.
type exchange struct {
	request []string
	want    string
}

func checkExchanges(t *testing.T, client *testClient, exchanges []exchange) {
	t.Helper()
	for _, e := range exchanges {
		if got := client.do(t, e.request...); got != e.want {
			t.Errorf("reply to %q = %q, want %q", e.request, got, e.want)
		}
	}
}

func TestStringCommands(t *testing.T) {
	const notInteger = "-ERR value is not an integer or out of range\r\n"
	const syntaxError = "-ERR syntax error\r\n"
	checkExchanges(t, dial(t, startServer(t)), []exchange{
		{[]string{"GET", "k"}, "$-1\r\n"},
		{[]string{"SET", "k", "v"}, "+OK\r\n"},
		{[]string{"get", "k"}, "$1\r\nv\r\n"},
		{[]string{"SET", "k", "other", "NX"}, "$-1\r\n"},
		{[]string{"SET", "new", "other", "xx"}, "$-1\r\n"},
		{[]string{"SET", "k", "w", "XX"}, "+OK\r\n"},
		{[]string{"SET", "k", "w", "NX", "XX"}, syntaxError},
		{[]string{"SET", "k", "w", "GET"}, syntaxError},
		{[]string{"MSET", "a", "1", "b", "2"}, "+OK\r\n"},
		{[]string{"MSET", "a", "1", "b"}, "-ERR wrong number of arguments for 'mset' command\r\n"},
		{[]string{"MGET", "a", "missing", "k"}, "*3\r\n$1\r\n1\r\n$-1\r\n$1\r\nw\r\n"},
		{[]string{"EXISTS", "a", "a", "missing"}, ":2\r\n"},
		{[]string{"DBSIZE"}, ":3\r\n"},
		{[]string{"DEL", "a", "b", "missing"}, ":2\r\n"},
		{[]string{"INCR", "n"}, ":1\r\n"},
		{[]string{"INCRBY", "n", "10"}, ":11\r\n"},
		{[]string{"DECR", "n"}, ":10\r\n"},
		{[]string{"DECRBY", "n", "20"}, ":-10\r\n"},
		{[]string{"INCRBY", "n", "x"}, notInteger},
		{[]string{"DECRBY", "n", "x"}, notInteger},
		{[]string{"INCR", "k"}, notInteger},
		{[]string{"INCRBY", "n", "-9223372036854775808"}, "-ERR increment or decrement would overflow\r\n"},
		{[]string{"DECRBY", "n", "-9223372036854775808"}, "-ERR decrement would overflow\r\n"},
	})
}

func TestConnectionCommands(t *testing.T) {
	checkExchanges(t, dial(t, startServer(t)), []exchange{
		{[]string{"PING"}, "+PONG\r\n"},
		{[]string{"PING", "hi"}, "$2\r\nhi\r\n"},
		{[]string{"PING", "a", "b"}, "-ERR wrong number of arguments for 'ping' command\r\n"},
		{[]string{"ECHO", "hi"}, "$2\r\nhi\r\n"},
		{[]string{"GET"}, "-ERR wrong number of arguments for 'get' command\r\n"},
		{[]string{"NoSuch", "a", "b"}, "-ERR unknown command 'NoSuch', with args beginning with: 'a' 'b' \r\n"},
		{[]string{"NOSUCH", strings.Repeat("x", 500), "b"}, "-ERR unknown command 'NOSUCH', with args beginning with: '" + strings.Repeat("x", 128) + "' \r\n"},
	})
}

func TestQuitClosesConnectionAfterReply(t *testing.T) {
	client := dial(t, startServer(t))
	client.send(t, request("QUIT")+request("PING"))
	got, err := io.ReadAll(client.replies)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "+OK\r\n" {
		t.Errorf("replies = %q, want only the reply to QUIT", got)
	}
}

func TestPipelinedRequestsGetRepliesInOrder(t *testing.T) {
	const count = 5000
	client := dial(t, startServer(t))
	var writer sync.WaitGroup
	defer writer.Wait()
	writer.Go(func() {
		if _, err := io.WriteString(client, strings.Repeat(request("INCR", "n"), count)); err != nil {
			t.Error(err)
		}
	})
	for i := 1; i <= count; i++ {
		if got, want := client.readReply(t), ":"+strconv.Itoa(i)+"\r\n"; got != want {
			t.Fatalf("reply %d = %q, want %q", i, got, want)
		}
	}
}

func TestReplyDoesNotWaitForRestOfNextRequest(t *testing.T) {
	client := dial(t, startServer(t))
	client.send(t, request("PING")+"*1\r\n$4\r\nPI")
	if got := client.readReply(t); got != "+PONG\r\n" {
		t.Errorf("reply = %q, want +PONG", got)
	}
	client.send(t, "NG\r\n")
	if got := client.readReply(t); got != "+PONG\r\n" {
		t.Errorf("reply to the completed request = %q, want +PONG", got)
	}
}

func TestProtocolErrorEndsConnection(t *testing.T) {
	client := dial(t, startServer(t))
	client.send(t, request("PING")+"GET / HTTP/1.1\r\n")
	got, err := io.ReadAll(client.replies)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "+PONG\r\n-ERR ") || !strings.Contains(string(got), "protocol error") {
		t.Errorf("replies = %q, want +PONG and a protocol error", got)
	}
}

func TestClientsShareDataAndDoNotBlockEachOther(t *testing.T) {
	addr := startServer(t)
	idle, first, second := dial(t, addr), dial(t, addr), dial(t, addr)
	idle.send(t, "*2\r\n$3\r\nGET")
	first.do(t, "SET", "k", "v")
	if got := second.do(t, "GET", "k"); got != "$1\r\nv\r\n" {
		t.Errorf("GET from another client = %q, want the value", got)
	}
}

func TestServeStopsWithConnectedClients(t *testing.T) {
	addr, stop := startStoppableServer(t)
	client := dial(t, addr)
	client.do(t, "PING")
	started := time.Now()
	if err := stop(); err != nil {
		t.Errorf("Serve() error = %v, want nil after the context is canceled", err)
	}
	if elapsed := time.Since(started); elapsed > testTimeout/2 {
		t.Errorf("Serve() took %v to stop with an idle client", elapsed)
	}
	if _, err := client.replies.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read after the server stopped: error = %v, want io.EOF", err)
	}
	if conn, err := net.Dial("tcp", addr); err == nil {
		conn.Close()
		t.Error("Dial() succeeded after the server stopped")
	}
}

func TestServeStopsWithClientThatDoesNotRead(t *testing.T) {
	addr, stop := startStoppableServer(t)
	client := dial(t, addr)
	client.do(t, "SET", "k", strings.Repeat("x", 64<<20))
	client.send(t, request("GET", "k"))
	if _, err := client.replies.Peek(1); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := stop(); err != nil {
			t.Errorf("Serve() error = %v", err)
		}
	}()
	select {
	case <-stopped:
	case <-time.After(testTimeout):
		t.Fatal("Serve() waits for a client that doesn't read its reply")
	}
}

// manualContext is a context whose cancellation reaches its dependents only when
// the test calls them.
type manualContext struct {
	context.Context
	done       chan struct{}
	dependents chan func()
}

func (c *manualContext) Done() <-chan struct{} { return c.done }

func (c *manualContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func (c *manualContext) AfterFunc(f func()) (stop func() bool) {
	c.dependents <- f
	return func() bool { return true }
}

// signalingListener closes accepting when Accept is first called.
type signalingListener struct {
	net.Listener
	accepting chan struct{}
	once      sync.Once
}

func (l *signalingListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.accepting) })
	return l.Listener.Accept()
}

func TestServeStopsNormallyWhenListenerClosesFirst(t *testing.T) {
	ctx := &manualContext{Context: context.Background(), done: make(chan struct{}), dependents: make(chan func(), 10)}
	listener := &signalingListener{Listener: listen(t), accepting: make(chan struct{})}
	served := make(chan error, 1)
	go func() {
		served <- New(store.New(), slog.New(slog.DiscardHandler)).Serve(ctx, listener)
	}()
	<-listener.accepting
	close(ctx.done)
	closeListener := <-ctx.dependents
	closeListener()
	if err := <-served; err != nil {
		t.Errorf("Serve() error = %v, want nil after the context is canceled", err)
	}
}

type failingListener struct {
	net.Listener
	failures int
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.failures > 0 {
		l.failures--
		return nil, os.ErrPermission
	}
	return l.Listener.Accept()
}

func TestServeContinuesAfterFailedAccept(t *testing.T) {
	listener := listen(t)
	serve(t, &failingListener{Listener: listener, failures: 2})
	if got := dial(t, listener.Addr().String()).do(t, "PING"); got != "+PONG\r\n" {
		t.Errorf("PING = %q, want +PONG", got)
	}
}

func TestServeDisconnectsClientsWhenListenerCloses(t *testing.T) {
	listener := listen(t)
	stop := serve(t, listener)
	client := dial(t, listener.Addr().String())
	client.do(t, "PING")
	listener.Close()
	if _, err := client.replies.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read after the listener closed: error = %v, want io.EOF", err)
	}
	if err := stop(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Serve() error = %v, want net.ErrClosed", err)
	}
}
