package server

import (
	"math"
	"strings"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

func (s *session) get(arguments []string) resp.Value {
	value, ok := s.store.Get(arguments[0])
	if !ok {
		return resp.Null{}
	}
	return resp.BulkString(value)
}

func (s *session) mget(keys []string) resp.Value {
	values := make(resp.Array, len(keys))
	for i, lookup := range s.store.GetMany(keys) {
		values[i] = resp.Null{}
		if lookup.Found {
			values[i] = resp.BulkString(lookup.Value)
		}
	}
	return values
}

func (s *session) set(arguments []string) resp.Value {
	options, ok := parseSetOptions(arguments[2:])
	if !ok {
		return syntaxError
	}
	if !s.store.Set(arguments[0], arguments[1], options) {
		return resp.Null{}
	}
	return replyOK
}

func parseSetOptions(arguments []string) (options store.SetOptions, ok bool) {
	for _, argument := range arguments {
		var condition store.Condition
		switch strings.ToUpper(argument) {
		case "NX":
			condition = store.IfMissing
		case "XX":
			condition = store.IfPresent
		default:
			return store.SetOptions{}, false
		}
		if options.Condition != store.Always && options.Condition != condition {
			return store.SetOptions{}, false
		}
		options.Condition = condition
	}
	return options, true
}

func (s *session) mset(arguments []string) resp.Value {
	if len(arguments)%2 != 0 {
		return wrongArgumentCount("mset")
	}
	pairs := make([]store.Pair, 0, len(arguments)/2)
	for i := 0; i < len(arguments); i += 2 {
		pairs = append(pairs, store.Pair{Key: arguments[i], Value: arguments[i+1]})
	}
	s.store.SetMany(pairs)
	return replyOK
}

func (s *session) incr(arguments []string) resp.Value {
	return s.increment(arguments[0], 1)
}

func (s *session) decr(arguments []string) resp.Value {
	return s.increment(arguments[0], -1)
}

func (s *session) incrby(arguments []string) resp.Value {
	delta, err := store.ParseInteger(arguments[1])
	if err != nil {
		return failure(err)
	}
	return s.increment(arguments[0], delta)
}

func (s *session) decrby(arguments []string) resp.Value {
	delta, err := store.ParseInteger(arguments[1])
	if err != nil {
		return failure(err)
	}
	if delta == math.MinInt64 {
		return resp.Error("ERR decrement would overflow") // Its negation doesn't fit in 64 bits.
	}
	return s.increment(arguments[0], -delta)
}

func (s *session) increment(key string, delta int64) resp.Value {
	sum, err := s.store.Increment(key, delta)
	if err != nil {
		return failure(err)
	}
	return resp.Integer(sum)
}
