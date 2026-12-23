package server

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

// session is the state of one client. It's quitting after the client asks to
// close the connection.
type session struct {
	id       int64
	store    *store.Store
	password string // Empty if clients don't need to log in.
	loggedIn bool
	quitting bool
}

// command describes a command. The argument limits don't count its name.
type command struct {
	minArguments int
	maxArguments int
	run          func(s *session, arguments []string) resp.Value
}

// unlimited is a maximum that a request can't exceed.
const unlimited = math.MaxInt

// commandsBeforeLogin are the names of the commands that a client can use before it
// logs in.
var commandsBeforeLogin = []string{"auth", "hello", "quit"}

// commands maps lowercase names to commands.
var commands = map[string]command{
	"auth":    {1, unlimited, (*session).auth},
	"dbsize":  {0, 0, (*session).dbsize},
	"decr":    {1, 1, (*session).decr},
	"decrby":  {2, 2, (*session).decrby},
	"del":     {1, unlimited, (*session).del},
	"echo":    {1, 1, (*session).echo},
	"exists":  {1, unlimited, (*session).exists},
	"expire":  {2, 2, (*session).expire},
	"get":     {1, 1, (*session).get},
	"hello":   {0, unlimited, (*session).hello},
	"incr":    {1, 1, (*session).incr},
	"incrby":  {2, 2, (*session).incrby},
	"mget":    {1, unlimited, (*session).mget},
	"mset":    {2, unlimited, (*session).mset},
	"persist": {1, 1, (*session).persist},
	"pexpire": {2, 2, (*session).pexpire},
	"ping":    {0, 1, (*session).ping},
	"pttl":    {1, 1, (*session).pttl},
	"quit":    {0, unlimited, (*session).quit},
	"scan":    {1, unlimited, (*session).scan},
	"set":     {2, unlimited, (*session).set},
	"ttl":     {1, 1, (*session).ttl},
}

// run runs a request, which has a command name and arguments, and returns its reply.
func (s *session) run(request []string) resp.Value {
	name, arguments := strings.ToLower(request[0]), request[1:]
	command, ok := commands[name]
	if !ok {
		return unknownCommand(request[0], arguments)
	}
	if len(arguments) < command.minArguments || len(arguments) > command.maxArguments {
		return wrongArgumentCount(name)
	}
	if !s.loggedIn && !slices.Contains(commandsBeforeLogin, name) {
		return resp.Error("NOAUTH Authentication required.")
	}
	return command.run(s, arguments)
}

const replyOK = resp.SimpleString("OK")

var errSyntax = errors.New("syntax error")

// failure returns the error reply for err.
func failure(err error) resp.Value {
	return resp.Error("ERR " + err.Error())
}

func wrongArgumentCount(name string) resp.Value {
	return resp.Error(fmt.Sprintf("ERR wrong number of arguments for '%s' command", name))
}

// unknownCommand repeats the start of the request, to help find a client that
// sends something else than commands.
func unknownCommand(name string, arguments []string) resp.Value {
	const maxRepeated = 128 // Bytes of the name, and of the arguments together.
	message := fmt.Sprintf("ERR unknown command '%s'", name[:min(len(name), maxRepeated)])
	if len(arguments) == 0 {
		return resp.Error(message)
	}
	var repeated strings.Builder
	for _, argument := range arguments {
		if repeated.Len() >= maxRepeated {
			break
		}
		fmt.Fprintf(&repeated, "'%s' ", argument[:min(len(argument), maxRepeated-repeated.Len())])
	}
	return resp.Error(message + ", with args beginning with: " + repeated.String())
}
