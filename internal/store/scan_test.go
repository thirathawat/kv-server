package store

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// scanAll calls between after each step, and returns every key that the scan returned.
func scanAll(s *Store, count int, pattern string, between func()) []string {
	var keys []string
	var cursor uint64
	for {
		var found []string
		cursor, found = s.Scan(cursor, count, pattern)
		keys = append(keys, found...)
		if cursor == 0 {
			return keys
		}
		between()
	}
}

func TestScanReturnsEachKeyOnce(t *testing.T) {
	s, _ := newTestStore(t)
	var want []string
	for i := range 25 {
		key := fmt.Sprintf("key%02d", i)
		mustSet(t, s, key, "", SetOptions{})
		want = append(want, key)
	}
	for _, count := range []int{1, 7, 25, math.MaxInt} {
		got := scanAll(s, count, "*", func() {})
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("keys with count %d = %q, want %q", count, got, want)
		}
	}
	if got := scanAll(s, 5, "key1?", func() {}); len(got) != 10 {
		t.Errorf("keys that match key1? = %q, want 10 keys", got)
	}
}

func TestScanOfEmptyStoreEnds(t *testing.T) {
	s, _ := newTestStore(t)
	for _, cursor := range []uint64{0, 5, math.MaxUint64} {
		if next, keys := s.Scan(cursor, 10, "*"); next != 0 || len(keys) != 0 {
			t.Errorf("Scan(%d) = %d, %q, want 0 and no keys", cursor, next, keys)
		}
	}
}

func TestScanReturnsKeysThatExistThroughout(t *testing.T) {
	for seed := range uint64(50) {
		random := rand.New(rand.NewPCG(seed, 0))
		s, clock := newTestStore(t)
		var stable []string
		for i := range 200 {
			key := fmt.Sprint("stable", i)
			mustSet(t, s, key, "", SetOptions{})
			stable = append(stable, key)
			mustSet(t, s, fmt.Sprint("removed", i), "", SetOptions{TTLMillis: random.Int64N(20) + 1})
		}
		got := scanAll(s, 10, "stable*", func() {
			clock.advance(time.Millisecond)
			s.removeExpired(random.IntN(50))
			if _, err := s.Delete([]string{fmt.Sprint("removed", random.IntN(200))}); err != nil {
				t.Fatal(err)
			}
			mustSet(t, s, fmt.Sprint("added", random.IntN(50)), "", SetOptions{})
			mustSet(t, s, stable[random.IntN(len(stable))], "changed", SetOptions{})
		})
		for _, key := range stable {
			if !slices.Contains(got, key) {
				t.Fatalf("seed %d: Scan() missed %q", seed, key)
			}
		}
	}
}
