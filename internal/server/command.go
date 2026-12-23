package server

import (
	"fmt"
	"math"
	"strings"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

// session is the state of one client. It's quitting after the client asks to
// close the connection.
type session struct {
	store    *store.Store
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

// commands maps lowercase names to commands.
var commands = map[string]command{
	"dbsize": {0, 0, (*session).dbsize},
	"decr":   {1, 1, (*session).decr},
	"decrby": {2, 2, (*session).decrby},
	"del":    {1, unlimited, (*session).del},
	"echo":   {1, 1, (*session).echo},
	"exists": {1, unlimited, (*session).exists},
	"get":    {1, 1, (*session).get},
	"incr":   {1, 1, (*session).incr},
	"incrby": {2, 2, (*session).incrby},
	"mget":   {1, unlimited, (*session).mget},
	"mset":   {2, unlimited, (*session).mset},
	"ping":   {0, 1, (*session).ping},
	"quit":   {0, unlimited, (*session).quit},
	"set":    {2, unlimited, (*session).set},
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
	return command.run(s, arguments)
}

const (
	replyOK     = resp.SimpleString("OK")
	syntaxError = resp.Error("ERR syntax error")
)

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
	var repeated strings.Builder
	for _, argument := range arguments {
		if repeated.Len() >= maxRepeated {
			break
		}
		fmt.Fprintf(&repeated, "'%s' ", argument[:min(len(argument), maxRepeated-repeated.Len())])
	}
	return resp.Error(fmt.Sprintf("ERR unknown command '%s', with args beginning with: %s", name[:min(len(name), maxRepeated)], repeated.String()))
}
