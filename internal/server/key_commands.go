package server

import "github.com/thirathawat/kv-server/internal/resp"

func (s *session) del(keys []string) resp.Value {
	return resp.Integer(s.store.Delete(keys))
}

func (s *session) exists(keys []string) resp.Value {
	return resp.Integer(s.store.Count(keys))
}

func (s *session) dbsize([]string) resp.Value {
	return resp.Integer(s.store.Len())
}
