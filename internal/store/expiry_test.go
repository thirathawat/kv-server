package store

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

type testClock struct {
	now time.Time
}

func newTestStore(t *testing.T) (*Store, *testClock) {
	t.Helper()
	clock := &testClock{now: time.UnixMilli(1_800_000_000_000)}
	s := openStore(t, t.TempDir())
	t.Cleanup(func() { closeStore(t, s) })
	s.now = func() time.Time { return clock.now }
	return s, clock
}

func (c *testClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func mustSet(t *testing.T, s *Store, key, value string, options SetOptions) {
	t.Helper()
	if ok, err := s.Set(key, value, options); !ok || err != nil {
		t.Fatalf("Set(%q) = %t, %v, want true", key, ok, err)
	}
}

func mustSetMany(t *testing.T, s *Store, pairs []Pair) {
	t.Helper()
	if err := s.SetMany(pairs); err != nil {
		t.Fatalf("SetMany() error = %v", err)
	}
}

func TestExpiredKeyIsMissing(t *testing.T) {
	const ttl = 1500
	uses := map[string]func(s *Store) bool{ // Each reports whether the key exists.
		"Get":     func(s *Store) bool { _, ok := s.Get("k"); return ok },
		"GetMany": func(s *Store) bool { return s.GetMany([]string{"k"})[0].Found },
		"Count":   func(s *Store) bool { return s.Count([]string{"k"}) == 1 },
		"Delete":  func(s *Store) bool { deleted, err := s.Delete([]string{"k"}); return deleted == 1 && err == nil },
		"TTL":     func(s *Store) bool { _, ok := s.TTL("k"); return ok },
		"Persist": func(s *Store) bool { ok, err := s.Persist("k"); return ok && err == nil },
		"Expire":  func(s *Store) bool { ok, err := s.Expire("k", 1); return ok && err == nil },
		"Set": func(s *Store) bool {
			ok, err := s.Set("k", "", SetOptions{Condition: IfPresent})
			return ok && err == nil
		},
		"Increment": func(s *Store) bool { sum, err := s.Increment("k", 1); return sum == 42 && err == nil },
		"Scan":      func(s *Store) bool { _, keys := s.Scan(0, 10, "*"); return len(keys) == 1 },
	}
	for name, exists := range uses {
		t.Run(name, func(t *testing.T) {
			for _, tt := range []struct {
				elapsed time.Duration
				want    bool
			}{{(ttl - 1) * time.Millisecond, true}, {ttl * time.Millisecond, false}} {
				s, clock := newTestStore(t)
				mustSet(t, s, "k", "41", SetOptions{TTLMillis: ttl})
				clock.advance(tt.elapsed)
				if got := exists(s); got != tt.want {
					t.Errorf("key exists after %v = %t, want %t", tt.elapsed, got, tt.want)
				}
			}
		})
	}
}

func TestTTL(t *testing.T) {
	s, clock := newTestStore(t)
	if _, ok := s.TTL("k"); ok {
		t.Error("TTL() of a missing key = true, want false")
	}
	check := func(step string, want int64) {
		t.Helper()
		if got, ok := s.TTL("k"); !ok || got != want {
			t.Errorf("TTL() after %s = %d, %t, want %d, true", step, got, ok, want)
		}
	}
	mustSet(t, s, "k", "1", SetOptions{})
	check("Set() without a TTL", NoExpiry)
	if ok, err := s.Expire("k", 5000); !ok || err != nil {
		t.Errorf("Expire() = %t, %v, want true", ok, err)
	}
	clock.advance(1200 * time.Millisecond)
	check("Expire() and 1.2 s", 3800)
	if _, err := s.Increment("k", 1); err != nil {
		t.Fatal(err)
	}
	check("Increment()", 3800)
	if ok, err := s.Persist("k"); !ok || err != nil {
		t.Errorf("Persist() = %t, %v, want true", ok, err)
	}
	check("Persist()", NoExpiry)
	if ok, err := s.Persist("k"); ok || err != nil {
		t.Errorf("Persist() of a key without a TTL = %t, %v, want false", ok, err)
	}
	mustSet(t, s, "k", "1", SetOptions{TTLMillis: 100})
	check("Set() with a TTL", 100)
	mustSet(t, s, "k", "1", SetOptions{})
	check("Set() without a TTL again", NoExpiry)
	mustSet(t, s, "k", "1", SetOptions{TTLMillis: 100})
	mustSetMany(t, s, []Pair{{"k", "2"}})
	check("SetMany()", NoExpiry)
}

func TestTTLOfKeyThatExpiresDuringCall(t *testing.T) {
	s, clock := newTestStore(t)
	mustSet(t, s, "k", "v", SetOptions{TTLMillis: 1})
	s.now = func() time.Time {
		defer clock.advance(2 * time.Millisecond)
		return clock.now
	}
	if got, ok := s.TTL("k"); !ok || got != 1 {
		t.Errorf("TTL() = %d, %t, want 1, true", got, ok)
	}
}

func TestKeyDoesNotExpireDuringCall(t *testing.T) {
	s, clock := newTestStore(t)
	mustSet(t, s, "k", "v", SetOptions{TTLMillis: 1})
	s.now = func() time.Time {
		defer clock.advance(time.Millisecond)
		return clock.now
	}
	want := []Lookup{{Value: "v", Found: true}, {Value: "v", Found: true}}
	if got := s.GetMany([]string{"k", "k"}); !slices.Equal(got, want) {
		t.Errorf("GetMany() = %v, want %v", got, want)
	}
}

func TestExpireWithoutTimeLeftDeletesKey(t *testing.T) {
	for _, ttl := range []int64{0, -1, math.MinInt64} {
		s, _ := newTestStore(t)
		mustSet(t, s, "k", "v", SetOptions{})
		if ok, err := s.Expire("k", ttl); !ok || err != nil {
			t.Errorf("Expire(%d) = %t, %v, want true", ttl, ok, err)
		}
		if got := s.Len(); got != 0 {
			t.Errorf("Len() after Expire(%d) = %d, want 0", ttl, got)
		}
	}
}

func TestInvalidTTLLeavesKeyUnchanged(t *testing.T) {
	s, _ := newTestStore(t)
	mustSet(t, s, "k", "v", SetOptions{})
	for _, ttl := range []int64{math.MaxInt64, -1} {
		if ok, err := s.Set("k", "new", SetOptions{TTLMillis: ttl}); ok || !errors.Is(err, ErrInvalidTTL) {
			t.Errorf("Set() with TTL %d = %t, %v, want ErrInvalidTTL", ttl, ok, err)
		}
	}
	for _, key := range []string{"k", "missing"} {
		if ok, err := s.Expire(key, math.MaxInt64); ok || !errors.Is(err, ErrInvalidTTL) {
			t.Errorf("Expire(%q) = %t, %v, want ErrInvalidTTL", key, ok, err)
		}
	}
	if value, _ := s.Get("k"); value != "v" {
		t.Errorf("Get() = %q, want the old value", value)
	}
	if ttl, _ := s.TTL("k"); ttl != NoExpiry {
		t.Errorf("TTL() = %d, want no expiry", ttl)
	}
}

func TestRemoveExpiredContinuesAfterDelete(t *testing.T) {
	s, _ := newTestStore(t)
	var keys []string
	for i := range 20 {
		keys = append(keys, fmt.Sprint("k", i))
		mustSet(t, s, keys[i], "", SetOptions{})
	}
	s.removeExpired(5)
	if _, err := s.Delete(keys[2:]); err != nil {
		t.Fatal(err)
	}
	s.removeExpired(5)
	if got := s.Len(); got != 2 {
		t.Errorf("Len() = %d, want 2", got)
	}
}

func TestRemoveExpiredFreesUnusedKeys(t *testing.T) {
	s, clock := newTestStore(t)
	for i := range 100 {
		mustSet(t, s, fmt.Sprint("expires", i), "", SetOptions{TTLMillis: 1000})
		mustSet(t, s, fmt.Sprint("stays", i), "", SetOptions{})
		mustSet(t, s, fmt.Sprint("later", i), "", SetOptions{TTLMillis: 2000})
	}
	clock.advance(time.Second)
	s.removeExpired(150)
	if got := s.Len(); got != 250 {
		t.Errorf("Len() after examining half of the keys = %d, want 250", got)
	}
	s.removeExpired(150)
	if got := s.Len(); got != 200 {
		t.Errorf("Len() after examining all keys = %d, want 200", got)
	}
	clock.advance(time.Second)
	s.removeExpired(1000)
	if got := s.Len(); got != 100 {
		t.Errorf("Len() after a second pass = %d, want 100", got)
	}
	for i := range 100 {
		if _, ok := s.Get(fmt.Sprint("stays", i)); !ok {
			t.Errorf("Get(%q) found nothing, want the key without a TTL", fmt.Sprint("stays", i))
		}
	}
}
