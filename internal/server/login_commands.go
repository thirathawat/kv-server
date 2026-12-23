package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

// defaultUser is the name of the only user.
const defaultUser = "default"

const wrongPassword = resp.Error("WRONGPASS invalid username-password pair or user is disabled.")

func (s *session) auth(arguments []string) resp.Value {
	if len(arguments) > 2 {
		return failure(errSyntax)
	}
	user, password := defaultUser, arguments[0]
	if len(arguments) == 2 {
		user, password = arguments[0], arguments[1]
	} else if s.password == "" {
		return resp.Error("ERR AUTH <password> called without any password configured for the default user. Are you sure your configuration is correct?")
	}
	if !s.login(user, password) {
		return wrongPassword
	}
	return replyOK
}

// login reports whether the user and the password are right. If the server has no
// password, every password is. A failed attempt doesn't log out a client that is
// logged in.
func (s *session) login(user, password string) bool {
	// Comparing hashes takes the same time for every wrong password.
	got, want := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(s.password))
	rightPassword := s.password == "" || subtle.ConstantTimeCompare(got[:], want[:]) == 1
	if user != defaultUser || !rightPassword {
		return false
	}
	s.loggedIn = true
	return true
}

const protocolVersion = 2

// hello describes the server, and can log in first. Clients use it to choose a
// protocol version, but the server has only one.
func (s *session) hello(arguments []string) resp.Value {
	if len(arguments) > 0 {
		version, err := store.ParseInteger(arguments[0])
		if err != nil {
			return resp.Error("ERR Protocol version is not an integer or out of range")
		}
		if version != protocolVersion {
			return resp.Error("NOPROTO unsupported protocol version")
		}
		arguments = arguments[1:]
	}
	var credentials []string
	for len(arguments) > 0 {
		if len(arguments) < 3 || strings.ToUpper(arguments[0]) != "AUTH" {
			return resp.Error(fmt.Sprintf("ERR Syntax error in HELLO option '%s'", arguments[0]))
		}
		credentials, arguments = arguments[1:3], arguments[3:]
	}
	if credentials != nil && !s.login(credentials[0], credentials[1]) {
		return wrongPassword
	}
	if !s.loggedIn {
		return resp.Error("NOAUTH HELLO must be called with the client already authenticated, otherwise the HELLO <proto> AUTH <user> <pass> option can be used to authenticate the client and select the RESP protocol version at the same time")
	}
	return resp.Array{
		resp.BulkString("server"), resp.BulkString("kv-server"),
		resp.BulkString("version"), resp.BulkString(moduleVersion()),
		resp.BulkString("proto"), resp.Integer(protocolVersion),
		resp.BulkString("id"), resp.Integer(s.id),
		resp.BulkString("mode"), resp.BulkString("standalone"),
		resp.BulkString("role"), resp.BulkString("master"),
		resp.BulkString("modules"), resp.Array{},
	}
}

func moduleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return info.Main.Version
}
