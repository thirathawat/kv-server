package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/thirathawat/kv-server/internal/journal"
)

const (
	syncInterval    = time.Second
	compactInterval = time.Second
	sweepInterval   = 100 * time.Millisecond
	sweepSize       = 10_000 // Keys that one step examines. It holds the lock meanwhile.
)

// Maintain frees the memory of expired keys, flushes changes to disk as the sync
// policy says, and compacts the journal, until ctx is canceled or changes can't be
// saved.
func (s *Store) Maintain(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	var compaction sync.WaitGroup
	defer compaction.Wait()
	defer cancel()
	// A snapshot can take longer than the time between flushes.
	compaction.Go(func() { s.compactRepeatedly(ctx) })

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

func (s *Store) compactRepeatedly(ctx context.Context) {
	ticker := time.NewTicker(compactInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.compact(ctx)
	}
}

// compact replaces the journal with a snapshot if it has grown enough. It holds the
// lock while it flushes the journal and copies the items, but not while it writes
// them.
func (s *Store) compact(ctx context.Context) {
	state, rotated := s.rotateJournal()
	if !rotated {
		return
	}
	err := s.journal.SaveSnapshot(ctx, state)
	// Without the snapshot, the journal files still have every change.
	if err != nil && !errors.Is(err, context.Canceled) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.fail(err)
	}
}

// rotateJournal continues the journal in a new file if it needs compaction, and
// returns the changes that create the items at that point.
func (s *Store) rotateJournal() (state []journal.Change, rotated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil || !s.journal.NeedsCompaction() {
		return nil, false
	}
	if err := s.journal.Rotate(); err != nil {
		s.fail(err)
		return nil, false
	}
	state = make([]journal.Change, len(s.order))
	for position, i := range s.order {
		state[position] = journal.Change{Kind: journal.Set, Key: i.key, Value: i.value, ExpiresAt: i.expiresAt}
	}
	return state, true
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
