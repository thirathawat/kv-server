package store

import (
	"context"
	"time"
)

// Scan returns the keys that match pattern among the next count keys, and the
// cursor for the next call. A scan starts with cursor 0 and is complete when Scan
// returns cursor 0. Together, the calls return every key that exists during the
// whole scan. They can return a key more than once, and can miss a key that is
// added or removed meanwhile.
//
// In pattern, ? matches any byte, * matches any number of bytes, [a-z] and [^a-z]
// match a byte in or outside a set, and a backslash makes the next byte literal.
func (s *Store) Scan(cursor uint64, count int, pattern string) (next uint64, keys []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	end := len(s.order)
	if cursor != 0 && cursor < uint64(end) {
		end = int(cursor)
	}
	start := max(end-count, 0)
	now := s.now().UnixMilli()
	for i := end - 1; i >= start; i-- {
		if !s.order[i].expired(now) && matches(pattern, s.order[i].key) {
			keys = append(keys, s.order[i].key)
		}
	}
	return uint64(start), keys
}

const (
	sweepInterval = 100 * time.Millisecond
	sweepSize     = 10_000 // Keys that one step examines. It holds the lock meanwhile.
)

// RemoveExpiredKeys frees the memory of expired keys until ctx is canceled. Without it,
// an expired key takes up memory until a client uses the key again.
func (s *Store) RemoveExpiredKeys(ctx context.Context) {
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.removeExpired(sweepSize)
		}
	}
}

// removeExpired removes the expired keys among the next count keys. After the
// last key, the next call starts over.
func (s *Store) removeExpired(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unswept == 0 {
		s.unswept = len(s.order)
	}
	end := min(s.unswept, len(s.order))
	start := max(end-count, 0)
	now := s.now().UnixMilli()
	for i := end - 1; i >= start; i-- {
		if s.order[i].expired(now) {
			s.remove(s.order[i])
		}
	}
	s.unswept = start
}
