package server

import (
	"net"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/thirathawat/kv-server/internal/resp"
)

const (
	loginRequiredReply = "-NOAUTH Authentication required.\r\n"
	wrongPasswordReply = "-WRONGPASS invalid username-password pair or user is disabled.\r\n"
)

// dialWithPassword connects to a new server that requires password.
func dialWithPassword(t *testing.T, password string) *testClient {
	t.Helper()
	listener := listen(t)
	serve(t, listener, password)
	return dial(t, listener.Addr().String())
}

func TestCommandsNeedLogin(t *testing.T) {
	client := dialWithPassword(t, "secret")
	for name := range commands {
		if name == "auth" || name == "hello" || name == "quit" {
			continue
		}
		request := append([]string{name}, slices.Repeat([]string{"v"}, commands[name].minArguments)...)
		if got := client.do(t, request...); got != loginRequiredReply {
			t.Errorf("reply to %s before login = %q, want %q", name, got, loginRequiredReply)
		}
	}
	checkExchanges(t, client, []exchange{
		{[]string{"NOSUCH"}, "-ERR unknown command 'NOSUCH'\r\n"},
		{[]string{"GET"}, "-ERR wrong number of arguments for 'get' command\r\n"},
		{[]string{"AUTH", "default", "secret", "x"}, syntaxError},
		{[]string{"AUTH", "wrong"}, wrongPasswordReply},
		{[]string{"AUTH", ""}, wrongPasswordReply},
		{[]string{"AUTH", "someone", "secret"}, wrongPasswordReply},
		{[]string{"DBSIZE"}, loginRequiredReply},
		{[]string{"AUTH", "secret"}, "+OK\r\n"},
		{[]string{"DBSIZE"}, ":0\r\n"},
		{[]string{"AUTH", "wrong"}, wrongPasswordReply},
		{[]string{"DBSIZE"}, ":0\r\n"},
	})
}

func TestRequestLimitsBeforeLogin(t *testing.T) {
	const tooLarge = "is over the limit\r\n"
	password := strings.Repeat("x", 16<<10-len("AUTH"))
	for _, tt := range []struct {
		name    string
		request []string
		want    string // The end of the reply.
	}{
		{"16 KiB", []string{"AUTH", password}, wrongPasswordReply},
		{"more than 16 KiB", []string{"AUTH", password + "x"}, tooLarge},
		{"10 arguments", append([]string{"NOSUCH"}, slices.Repeat([]string{"a"}, 9)...), "'a' \r\n"},
		{"11 arguments", append([]string{"NOSUCH"}, slices.Repeat([]string{"a"}, 10)...), tooLarge},
	} {
		client := dialWithPassword(t, "secret")
		if got := client.do(t, tt.request...); !strings.HasSuffix(got, tt.want) {
			t.Errorf("reply to %s before login = %.200q, want it to end with %q", tt.name, got, tt.want)
		}
	}
	client := dialWithPassword(t, "secret")
	checkExchanges(t, client, []exchange{
		{[]string{"AUTH", "secret"}, "+OK\r\n"},
		{[]string{"SET", "k", password + "x"}, "+OK\r\n"},
	})
}

func TestRepliesBeforeLoginAreNotQueued(t *testing.T) {
	replies := &replyStream{conn: discardConn{}}
	requests := resp.NewReader(strings.NewReader(strings.Repeat("*1\r\n$5\r\nHELLO\r\n", 200)))
	client := &session{password: "secret"}
	if err := client.answer(requests, replies); err != nil {
		t.Fatal(err)
	}
	if got := cap(replies.pending); got > 1<<10 {
		t.Errorf("queue after 200 requests holds %d bytes, want less than 1 KiB", got)
	}
}

// discardConn is a connection to a client that reads every reply.
type discardConn struct{ net.Conn }

func (discardConn) Write(b []byte) (int, error) { return len(b), nil }

func TestQuitNeedsNoLogin(t *testing.T) {
	if got := dialWithPassword(t, "secret").do(t, "QUIT"); got != "+OK\r\n" {
		t.Errorf("QUIT before login = %q, want +OK", got)
	}
}

func TestLoginAppliesToOneClient(t *testing.T) {
	listener := listen(t)
	serve(t, listener, "secret")
	first, second := dial(t, listener.Addr().String()), dial(t, listener.Addr().String())
	if got := first.do(t, "AUTH", "default", "secret"); got != "+OK\r\n" {
		t.Errorf("AUTH with the default user = %q, want +OK", got)
	}
	if got := second.do(t, "PING"); got != loginRequiredReply {
		t.Errorf("PING from another client = %q, want %q", got, loginRequiredReply)
	}
}

func TestLoginToServerWithoutPassword(t *testing.T) {
	checkExchanges(t, dial(t, startServer(t)), []exchange{
		{[]string{"AUTH", "secret"}, "-ERR AUTH <password> called without any password configured for the default user. Are you sure your configuration is correct?\r\n"},
		{[]string{"AUTH", "default", "secret"}, "+OK\r\n"},
		{[]string{"AUTH", "someone", "secret"}, wrongPasswordReply},
		{[]string{"HELLO", "2", "AUTH", "someone", "secret"}, wrongPasswordReply},
		{[]string{"PING"}, "+PONG\r\n"},
	})
}

func TestClientsHaveDifferentIDs(t *testing.T) {
	addr := startServer(t)
	for _, want := range []string{"$2\r\nid\r\n:1\r\n", "$2\r\nid\r\n:2\r\n"} {
		if got := dial(t, addr).do(t, "HELLO"); !strings.Contains(got, want) {
			t.Errorf("HELLO = %q, want the ID %q", got, want)
		}
	}
}

func TestHello(t *testing.T) {
	client := dialWithPassword(t, "secret")
	loginFirst := client.do(t, "HELLO", "2")
	if !strings.HasPrefix(loginFirst, "-NOAUTH ") {
		t.Errorf("HELLO before login = %q, want NOAUTH", loginFirst)
	}
	checkExchanges(t, client, []exchange{
		{[]string{"HELLO", "3", "AUTH", "default", "secret"}, "-NOPROTO unsupported protocol version\r\n"},
		{[]string{"HELLO", "x"}, "-ERR Protocol version is not an integer or out of range\r\n"},
		{[]string{"HELLO", "2", "auth", "default"}, "-ERR Syntax error in HELLO option 'auth'\r\n"},
		{[]string{"HELLO", "2", "AUTH", "default", "secret", "x"}, "-ERR Syntax error in HELLO option 'x'\r\n"},
		{[]string{"HELLO", "2", "AUTH", "default", "wrong"}, wrongPasswordReply},
		{[]string{"PING"}, loginRequiredReply},
	})
	// Some clients read the fields by position.
	want := regexp.MustCompile(`^\*14\r\n` +
		`\$6\r\nserver\r\n\$9\r\nkv-server\r\n` +
		`\$7\r\nversion\r\n\$\d+\r\n[^\r]*\r\n` +
		`\$5\r\nproto\r\n:2\r\n` +
		`\$2\r\nid\r\n:1\r\n` +
		`\$4\r\nmode\r\n\$10\r\nstandalone\r\n` +
		`\$4\r\nrole\r\n\$6\r\nmaster\r\n` +
		`\$7\r\nmodules\r\n\*0\r\n$`)
	for _, request := range [][]string{{"HELLO", "2", "auth", "default", "secret"}, {"HELLO", "2"}, {"HELLO"}} {
		if got := client.do(t, request...); !want.MatchString(got) {
			t.Errorf("reply to %q = %q, want the fields that Redis sends", request, got)
		}
	}
	if got := client.do(t, "PING"); got != "+PONG\r\n" {
		t.Errorf("PING after HELLO with AUTH = %q, want +PONG", got)
	}
}
