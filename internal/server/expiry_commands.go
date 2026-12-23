package server

import (
	"errors"
	"math"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

const millisPerSecond = 1000

func (s *session) expire(arguments []string) resp.Value {
	return s.setTTL("expire", arguments, millisPerSecond)
}

func (s *session) pexpire(arguments []string) resp.Value {
	return s.setTTL("pexpire", arguments, 1)
}

// setTTL runs a command whose arguments are a key and a TTL in a unit of
// unitMillis milliseconds.
func (s *session) setTTL(name string, arguments []string, unitMillis int64) resp.Value {
	ttlMillis, err := parseTTL(arguments[1], unitMillis)
	if err != nil {
		return ttlFailure(name, err)
	}
	ok, err := s.store.Expire(arguments[0], ttlMillis)
	if err != nil {
		return ttlFailure(name, err)
	}
	return boolean(ok)
}

func (s *session) persist(arguments []string) resp.Value {
	ok, err := s.store.Persist(arguments[0])
	if err != nil {
		return failure(err)
	}
	return boolean(ok)
}

// missingKeyTTL is the reply to TTL and PTTL for a key that doesn't exist.
const missingKeyTTL = resp.Integer(-2)

func (s *session) ttl(arguments []string) resp.Value {
	ttlMillis, ok := s.store.TTL(arguments[0])
	if !ok {
		return missingKeyTTL
	}
	return resp.Integer(roundToSeconds(ttlMillis))
}

func (s *session) pttl(arguments []string) resp.Value {
	ttlMillis, ok := s.store.TTL(arguments[0])
	if !ok {
		return missingKeyTTL
	}
	return resp.Integer(ttlMillis)
}

// roundToSeconds converts a TTL to the nearest number of seconds. It keeps
// store.NoExpiry, which is also the reply for a key that doesn't expire.
func roundToSeconds(ttlMillis int64) int64 {
	if ttlMillis == store.NoExpiry {
		return ttlMillis
	}
	seconds := ttlMillis / millisPerSecond
	if ttlMillis%millisPerSecond >= millisPerSecond/2 {
		seconds++
	}
	return seconds
}

// parseTTL reads a TTL in a unit of unitMillis milliseconds and converts it to
// milliseconds.
func parseTTL(text string, unitMillis int64) (int64, error) {
	ttl, err := store.ParseInteger(text)
	if err != nil {
		return 0, err
	}
	if ttl > math.MaxInt64/unitMillis || ttl < math.MinInt64/unitMillis {
		return 0, store.ErrInvalidTTL
	}
	return ttl * unitMillis, nil
}

// ttlFailure returns the error reply of a command with a TTL argument.
func ttlFailure(name string, err error) resp.Value {
	if errors.Is(err, store.ErrInvalidTTL) {
		return resp.Error("ERR invalid expire time in '" + name + "' command")
	}
	return failure(err)
}

func boolean(b bool) resp.Value {
	if b {
		return resp.Integer(1)
	}
	return resp.Integer(0)
}
