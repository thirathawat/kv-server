package store

import (
	"context"
	"time"

	"github.com/thirathawat/kv-server/internal/journal"
)

const (
	syncInterval  = time.Second
	sweepInterval = 100 * time.Millisecond
	sweepSize     = 10_000 // Keys that one step examines. It holds the lock meanwhile.
)

// Maintain frees the memory of expired keys and flushes changes to disk as the sync
// policy says, until ctx is canceled or changes can't be saved.
func (s *Store) Maintain(ctx context.Context) {
	sweep := time.NewTicker(sweepInterval)
	defer sweep.Stop()
	flush := time.NewTicker(syncInterval)
	defer flush.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.failed:
			return
		case <-sweep.C:
			s.removeExpired(sweepSize)
		case <-flush.C:
			s.flush()
		}
	}
}

func (s *Store) flush() {
	if s.policy == journal.Never {
		return
	}
	if err := s.syncJournal(); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.fail(err)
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
