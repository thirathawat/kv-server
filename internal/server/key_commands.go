package server

import (
	"math"
	"strconv"
	"strings"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

func (s *session) del(keys []string) resp.Value {
	deleted, err := s.store.Delete(keys)
	if err != nil {
		return failure(err)
	}
	return resp.Integer(deleted)
}

func (s *session) exists(keys []string) resp.Value {
	return resp.Integer(s.store.Count(keys))
}

func (s *session) dbsize([]string) resp.Value {
	return resp.Integer(s.store.Len())
}

func (s *session) scan(arguments []string) resp.Value {
	cursor, err := strconv.ParseUint(arguments[0], 10, 64)
	if err != nil {
		return resp.Error("ERR invalid cursor")
	}
	count, pattern, err := parseScanOptions(arguments[1:])
	if err != nil {
		return failure(err)
	}
	next, keys := s.store.Scan(cursor, count, pattern)
	values := make(resp.Array, len(keys))
	for i, key := range keys {
		values[i] = resp.BulkString(key)
	}
	return resp.Array{resp.BulkString(strconv.FormatUint(next, 10)), values}
}

func parseScanOptions(arguments []string) (count int, pattern string, err error) {
	count, pattern = 10, "*"
	for i := 0; i < len(arguments); i += 2 {
		if i+1 == len(arguments) {
			return 0, "", errSyntax
		}
		switch strings.ToUpper(arguments[i]) {
		case "MATCH":
			pattern = arguments[i+1]
		case "COUNT":
			number, err := store.ParseInteger(arguments[i+1])
			if err != nil {
				return 0, "", err
			}
			if number < 1 {
				return 0, "", errSyntax
			}
			count = int(min(number, math.MaxInt))
		default:
			return 0, "", errSyntax
		}
	}
	return count, pattern, nil
}
