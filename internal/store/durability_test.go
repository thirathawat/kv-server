package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thirathawat/kv-server/internal/journal"
)

func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir, journal.Never, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return s
}

func closeStore(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

// contents returns the value and the expiry of every key that s holds.
func contents(s *Store) map[string]item {
	items := make(map[string]item, len(s.items))
	for key, i := range s.items {
		items[key] = item{key: key, value: i.value, expiresAt: i.expiresAt}
	}
	return items
}

func TestReopenedStoreHasEveryChange(t *testing.T) {
	const farFuture = 1 << 50 // In milliseconds, so that nothing expires during the test.
	changes := []struct {
		name  string
		apply func(s *Store) error
	}{
		{"Set", func(s *Store) error { _, err := s.Set("a", "1", SetOptions{TTLMillis: farFuture}); return err }},
		{"Set without TTL", func(s *Store) error { _, err := s.Set("a", "\x00\r\n", SetOptions{}); return err }},
		{"SetMany", func(s *Store) error { return s.SetMany([]Pair{{"b", "2"}, {"c", "3"}, {"b", "4"}}) }},
		{"Increment", func(s *Store) error { _, err := s.Increment("b", 5); return err }},
		{"Expire", func(s *Store) error { _, err := s.Expire("c", farFuture); return err }},
		{"Persist", func(s *Store) error { _, err := s.Persist("c"); return err }},
		{"Expire without time left", func(s *Store) error { _, err := s.Expire("c", 0); return err }},
		{"Delete", func(s *Store) error { _, err := s.Delete([]string{"a", "missing", "a", "b"}); return err }},
	}
	dir := t.TempDir()
	s := openStore(t, dir)
	for _, change := range changes {
		before := fmt.Sprint(contents(s))
		if err := change.apply(s); err != nil {
			t.Fatalf("%s: error = %v", change.name, err)
		}
		want := contents(s)
		if fmt.Sprint(want) == before {
			t.Errorf("%s changed nothing, want a change to reopen", change.name)
		}
		closeStore(t, s)
		s = openStore(t, dir)
		if got := contents(s); !maps.Equal(got, want) {
			t.Errorf("contents after %s and reopening = %+v, want %+v", change.name, got, want)
		}
	}
	closeStore(t, s)
}

func TestReopenedStoreMatchesAfterRandomChanges(t *testing.T) {
	dir := t.TempDir()
	random := rand.New(rand.NewPCG(3, 4))
	s := openStore(t, dir)
	clock := &testClock{now: time.Now()}
	s.now = func() time.Time { return clock.now }
	for range 5000 {
		key := fmt.Sprint("k", random.IntN(50))
		var err error
		switch random.IntN(6) {
		case 0:
			_, err = s.Set(key, fmt.Sprint(random.IntN(100)), SetOptions{TTLMillis: random.Int64N(200) + 1})
		case 1:
			_, err = s.Increment(key, 1)
		case 2:
			_, err = s.Expire(key, random.Int64N(200))
		case 3:
			_, err = s.Persist(key)
		case 4:
			_, err = s.Delete([]string{key})
		case 5:
			clock.advance(10 * time.Millisecond)
			s.removeExpired(20)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	s.removeExpired(len(s.order))
	s.removeExpired(len(s.order))
	want := contents(s)
	closeStore(t, s)

	reopened := openStore(t, dir)
	defer closeStore(t, reopened)
	reopened.now = s.now
	reopened.removeExpired(len(reopened.order))
	if got := contents(reopened); !maps.Equal(got, want) {
		t.Errorf("contents after reopening = %+v, want %+v", got, want)
	}
}

// Later versions of the server must still read this journal. If the format has to
// change, give the file header a new version.
func TestJournalFormat(t *testing.T) {
	const want = "KVSERV01-\x00\x00\x00\x11\xfe8\xe4\xee`\xa7R\x01\x01k\x01v\xff\xff\xff\xff\xff\xff\xff\x7f\x01\x05stays\x00\xff\xff\xff\xff\xff\xff\xff\x7f\x01\x04gone\x01x\xff\xff\xff\xff\xff\xff\xff\x7f\v\x00\x00\x00s\xa15\"yIP\xf1\x02\x01k\x00P\\\x18\xa3\x01\x00\x00\x06\x00\x00\x00\xd5\xeb\xa0\xac\xb2\xe7q\x9d\x03\x04gone"
	dir := t.TempDir()
	s := openStore(t, dir)
	s.now = func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	if err := s.SetMany([]Pair{{"k", "v"}, {"stays", ""}, {"gone", "x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Expire("k", 100_000_000_000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete([]string{"gone"}); err != nil {
		t.Fatal(err)
	}
	closeStore(t, s)
	path := filepath.Join(dir, "journal-1")
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("journal = %+q, %v, want %+q", got, err, want)
	}

	if err := os.WriteFile(path, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, dir)
	wantItems := map[string]item{
		"k":     {key: "k", value: "v", expiresAt: 1_800_000_000_000},
		"stays": {key: "stays", expiresAt: never},
	}
	if got := contents(s); !maps.Equal(got, wantItems) {
		t.Errorf("contents = %+v, want %+v", got, wantItems)
	}
	closeStore(t, s)
}

func TestOpenRefusesExpiryOfMissingKey(t *testing.T) {
	dir := t.TempDir()
	logger := slog.New(slog.DiscardHandler)
	j, err := journal.Open(dir, journal.Never, logger, func(journal.Change) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Append([]journal.Change{{Kind: journal.SetExpiry, Key: "missing"}}); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, journal.Never, logger); err == nil {
		t.Error("Open() succeeded, want an error")
	}
}

func TestFailedSaveStopsStore(t *testing.T) {
	s := openStore(t, t.TempDir())
	mustSet(t, s, "k", "1", SetOptions{TTLMillis: 1 << 40})
	if err := s.journal.Close(); err != nil {
		t.Fatal(err)
	}
	writes := map[string]func() error{
		"Set":       func() error { _, err := s.Set("k", "2", SetOptions{}); return err },
		"SetMany":   func() error { return s.SetMany([]Pair{{"k", "2"}}) },
		"Increment": func() error { _, err := s.Increment("k", 1); return err },
		"Expire":    func() error { _, err := s.Expire("k", 1000); return err },
		"Persist":   func() error { _, err := s.Persist("k"); return err },
		"Delete":    func() error { _, err := s.Delete([]string{"k"}); return err },
	}
	for name, write := range writes {
		if err := write(); !errors.Is(err, ErrNotSaved) {
			t.Errorf("%s() error = %v, want ErrNotSaved", name, err)
		}
	}
	if value, _ := s.Get("k"); value != "1" {
		t.Errorf("Get() = %q, want the last saved value", value)
	}
	s.Maintain(t.Context()) // Returns, although nothing cancels the context.
	if err := s.Close(); !errors.Is(err, s.failure) {
		t.Errorf("Close() error = %v, want the reason of the failed save", err)
	}
}

func TestMaintainFlushesAsPolicySays(t *testing.T) {
	t.Parallel()
	for policy, wantFlush := range map[journal.SyncPolicy]bool{
		journal.EverySecond: true,
		journal.Always:      true, // For changes that a crash left unflushed.
		journal.Never:       false,
	} {
		s, err := Open(t.TempDir(), policy, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		flushFailed := errors.New("flush failed")
		s.syncJournal = func() error { return flushFailed }
		ctx, cancel := context.WithTimeout(t.Context(), 2*syncInterval)
		s.Maintain(ctx)
		cancel()
		if err := s.Close(); errors.Is(err, flushFailed) != wantFlush {
			t.Errorf("policy %d: Close() error = %v, want the failed flush: %t", policy, err, wantFlush)
		}
	}
}

func TestMaintainStopsWithContext(t *testing.T) {
	s, clock := newTestStore(t)
	mustSet(t, s, "k", "v", SetOptions{TTLMillis: 1})
	clock.advance(time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	maintained := make(chan struct{})
	go func() {
		defer close(maintained)
		s.Maintain(ctx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for s.Len() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.Len(); got != 0 {
		t.Errorf("Len() = %d, want 0 after Maintain() removes the expired key", got)
	}
	cancel()
	<-maintained
}
