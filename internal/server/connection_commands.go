package server

import "github.com/thirathawat/kv-server/internal/resp"

func (s *session) ping(arguments []string) resp.Value {
	if len(arguments) == 1 {
		return resp.BulkString(arguments[0])
	}
	return resp.SimpleString("PONG")
}

func (s *session) echo(arguments []string) resp.Value {
	return resp.BulkString(arguments[0])
}

func (s *session) quit([]string) resp.Value {
	s.quitting = true
	return replyOK
}
