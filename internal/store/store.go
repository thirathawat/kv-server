// Package store holds the keys and their values.
package store

import (
	"errors"
	"math"
	"strconv"
	"sync"
)

// Errors that a value or an argument can cause.
var (
	ErrNotInteger = errors.New("value is not an integer or out of range")
	ErrOverflow   = errors.New("increment or decrement would overflow")
)

// Store maps keys to values. Its methods are atomic and safe for concurrent use.
type Store struct {
	mu     sync.Mutex
	values map[string]string
}

// New returns an empty store.
func New() *Store {
	return &Store{values: make(map[string]string)}
}

// Get returns the value of key, and reports whether the key exists.
func (s *Store) Get(key string) (value string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok = s.values[key]
	return value, ok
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
	lookups := make([]Lookup, len(keys))
	for i, key := range keys {
		value, ok := s.values[key]
		lookups[i] = Lookup{Value: value, Found: ok}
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

// SetOptions changes how Set works. The zero value always sets the key.
type SetOptions struct {
	Condition Condition
}

// Set gives key a value, and reports whether the condition in options allowed it.
func (s *Store) Set(key, value string, options SetOptions) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, exists := s.values[key]
	if options.Condition == IfMissing && exists || options.Condition == IfPresent && !exists {
		return false
	}
	s.values[key] = value
	return true
}

// Pair is a key and its value.
type Pair struct {
	Key, Value string
}

// SetMany sets all pairs. If a key repeats, its last value wins.
func (s *Store) SetMany(pairs []Pair) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pair := range pairs {
		s.values[pair.Key] = pair.Value
	}
}

// Delete removes keys and returns how many of them existed.
func (s *Store) Delete(keys []string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := len(s.values)
	for _, key := range keys {
		delete(s.values, key)
	}
	return before - len(s.values)
}

// Count returns how many of keys exist. It counts a repeated key each time.
func (s *Store) Count(keys []string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, key := range keys {
		if _, ok := s.values[key]; ok {
			count++
		}
	}
	return count
}

// Increment adds delta to the integer at key and returns the sum. A missing key
// counts as 0. The error is ErrNotInteger if the value isn't an integer, or
// ErrOverflow if the sum doesn't fit in 64 bits. An error leaves the key unchanged.
func (s *Store) Increment(key string, delta int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var number int64
	if value, ok := s.values[key]; ok {
		var err error
		if number, err = ParseInteger(value); err != nil {
			return 0, err
		}
	}
	if delta > 0 && number > math.MaxInt64-delta || delta < 0 && number < math.MinInt64-delta {
		return 0, ErrOverflow
	}
	number += delta
	s.values[key] = strconv.FormatInt(number, 10)
	return number, nil
}

// Len returns the number of keys.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.values)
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
