// Package store holds the keys and their values.
package store

import (
	"errors"
	"math"
	"strconv"
	"sync"
	"time"
)

// Errors that a value or an argument can cause.
var (
	ErrNotInteger = errors.New("value is not an integer or out of range")
	ErrOverflow   = errors.New("increment or decrement would overflow")
	ErrInvalidTTL = errors.New("invalid time to live")
)

// Store maps keys to values. Its methods are atomic and safe for concurrent use.
// A key whose time to live (TTL) has passed counts as missing.
type Store struct {
	now func() time.Time

	mu    sync.Mutex
	items map[string]*item
	// order has every item, for traversals that release the lock between their
	// steps. They go from the end to the start. A removed item's place goes to the
	// last item, which a traversal has either visited or still finds there.
	order []*item
	// unswept is the number of items at the start of order that the current
	// search for expired keys hasn't reached.
	unswept int
}

// item is a key and its value. Its position is its index in Store.order.
type item struct {
	key, value string
	expiresAt  int64
	position   int
}

// never is the expiresAt of a key that doesn't expire. Otherwise, expiresAt is a
// Unix time in milliseconds.
const never = math.MaxInt64

func (i *item) expired(now int64) bool {
	return i.expiresAt <= now
}

// New returns an empty store.
func New() *Store {
	return &Store{now: time.Now, items: make(map[string]*item)}
}

// Get returns the value of key, and reports whether the key exists.
func (s *Store) Get(key string) (value string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	found := s.find(key, now)
	if found == nil {
		return "", false
	}
	return found.value, true
}

// Lookup is the result of looking up a key.
type Lookup struct {
	Value string
	Found bool
}

// GetMany looks up every key and returns the results in the same order.
func (s *Store) GetMany(keys []string) []Lookup {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	lookups := make([]Lookup, len(keys))
	for i, key := range keys {
		if found := s.find(key, now); found != nil {
			lookups[i] = Lookup{Value: found.value, Found: true}
		}
	}
	return lookups
}

// Condition says when to set a key.
type Condition int

// The conditions for setting a key.
const (
	Always Condition = iota
	IfMissing
	IfPresent
)

// SetOptions changes how Set works. The zero value always sets the key, and the
// key doesn't expire. TTLMillis is the time to live in milliseconds, or 0 for a
// key that doesn't expire.
type SetOptions struct {
	Condition Condition
	TTLMillis int64
}

// Set gives key a value and replaces its TTL. It reports whether the condition in
// options allowed that. The error is ErrInvalidTTL if the TTL is negative or too
// large.
func (s *Store) Set(key, value string, options SetOptions) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	expiresAt := int64(never)
	if options.TTLMillis != 0 {
		var err error
		if expiresAt, err = expiryAfter(now, options.TTLMillis); err != nil {
			return false, err
		}
	}
	exists := s.find(key, now) != nil
	if options.Condition == IfMissing && exists || options.Condition == IfPresent && !exists {
		return false, nil
	}
	s.put(key, value, expiresAt)
	return true, nil
}

// Pair is a key and its value.
type Pair struct {
	Key, Value string
}

// SetMany sets all pairs without a TTL. If a key repeats, its last value wins.
func (s *Store) SetMany(pairs []Pair) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pair := range pairs {
		s.put(pair.Key, pair.Value, never)
	}
}

// Delete removes keys and returns how many of them existed.
func (s *Store) Delete(keys []string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	deleted := 0
	for _, key := range keys {
		if found := s.find(key, now); found != nil {
			s.remove(found)
			deleted++
		}
	}
	return deleted
}

// Count returns how many of keys exist. It counts a repeated key each time.
func (s *Store) Count(keys []string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	count := 0
	for _, key := range keys {
		if s.find(key, now) != nil {
			count++
		}
	}
	return count
}

// Increment adds delta to the integer at key, keeps the TTL, and returns the sum.
// A missing key counts as 0. The error is ErrNotInteger if the value isn't an
// integer, or ErrOverflow if the sum doesn't fit in 64 bits. An error leaves the
// key unchanged.
func (s *Store) Increment(key string, delta int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	var number int64
	expiresAt := int64(never)
	if found := s.find(key, now); found != nil {
		var err error
		if number, err = ParseInteger(found.value); err != nil {
			return 0, err
		}
		expiresAt = found.expiresAt
	}
	if delta > 0 && number > math.MaxInt64-delta || delta < 0 && number < math.MinInt64-delta {
		return 0, ErrOverflow
	}
	number += delta
	s.put(key, strconv.FormatInt(number, 10), expiresAt)
	return number, nil
}

// Expire gives key a TTL in milliseconds, and reports whether the key exists. If
// the TTL is 0 or less, it deletes the key. The error is ErrInvalidTTL if the TTL
// is too large.
func (s *Store) Expire(key string, ttlMillis int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	var expiresAt int64
	if ttlMillis > 0 {
		var err error
		if expiresAt, err = expiryAfter(now, ttlMillis); err != nil {
			return false, err
		}
	}
	found := s.find(key, now)
	if found == nil {
		return false, nil
	}
	if ttlMillis <= 0 {
		s.remove(found)
		return true, nil
	}
	found.expiresAt = expiresAt
	return true, nil
}

// Persist removes the TTL of key, and reports whether the key had one.
func (s *Store) Persist(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	found := s.find(key, now)
	if found == nil || found.expiresAt == never {
		return false
	}
	found.expiresAt = never
	return true
}

// NoExpiry is the TTL of a key that doesn't expire.
const NoExpiry = -1

// TTL returns the milliseconds that key has left, or NoExpiry, and reports
// whether the key exists.
func (s *Store) TTL(key string) (ttlMillis int64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	found := s.find(key, now)
	if found == nil {
		return 0, false
	}
	if found.expiresAt == never {
		return NoExpiry, true
	}
	return found.expiresAt - now, true
}

// Len returns the number of keys. The count can include keys that expired
// recently.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.order)
}

// find returns the item of key, or nil if the key is missing at a Unix time in
// milliseconds. It removes the item if it has expired. The caller holds s.mu, as for
// all methods below.
func (s *Store) find(key string, now int64) *item {
	found, ok := s.items[key]
	if !ok {
		return nil
	}
	if found.expired(now) {
		s.remove(found)
		return nil
	}
	return found
}

func (s *Store) put(key, value string, expiresAt int64) {
	if existing, ok := s.items[key]; ok {
		existing.value, existing.expiresAt = value, expiresAt
		return
	}
	added := &item{key: key, value: value, expiresAt: expiresAt, position: len(s.order)}
	s.items[key] = added
	s.order = append(s.order, added)
}

func (s *Store) remove(removed *item) {
	delete(s.items, removed.key)
	last := len(s.order) - 1
	moved := s.order[last]
	s.order[removed.position] = moved
	moved.position = removed.position
	s.order[last] = nil
	s.order = s.order[:last]
}

// expiryAfter returns the Unix time that is a positive number of milliseconds after
// now.
func expiryAfter(now, ttlMillis int64) (int64, error) {
	if ttlMillis <= 0 || ttlMillis >= never-now {
		return 0, ErrInvalidTTL
	}
	return now + ttlMillis, nil
}

// ParseInteger reads a signed 64-bit number in the only form that Increment
// writes, without a plus sign, leading zeros, or spaces. Otherwise it returns
// ErrNotInteger.
func ParseInteger(text string) (int64, error) {
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil || strconv.FormatInt(number, 10) != text {
		return 0, ErrNotInteger
	}
	return number, nil
}
