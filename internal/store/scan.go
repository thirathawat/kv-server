package store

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
