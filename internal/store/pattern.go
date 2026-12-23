package store

// matches reports whether all of text matches pattern, as Scan describes.
func matches(pattern, text string) bool {
	// After a mismatch, the last star takes one more byte of retryText. An earlier
	// star never has to, because the last one can take the same bytes.
	var afterStar, retryText string
	for text != "" || pattern != "" {
		if pattern != "" && pattern[0] == '*' {
			pattern = pattern[1:]
			afterStar, retryText = pattern, text
			continue
		}
		if pattern != "" && text != "" {
			if rest, ok := matchByte(pattern, text[0]); ok {
				pattern, text = rest, text[1:]
				continue
			}
		}
		if retryText == "" {
			return false
		}
		retryText = retryText[1:]
		pattern, text = afterStar, retryText
	}
	return true
}

// matchByte reports whether b matches the first element of a pattern that isn't
// empty and doesn't start with a star. It returns the pattern after that element.
func matchByte(pattern string, b byte) (rest string, ok bool) {
	switch {
	case pattern[0] == '?':
		return pattern[1:], true
	case pattern[0] == '[':
		return matchSet(pattern[1:], b)
	case pattern[0] == '\\' && len(pattern) > 1:
		pattern = pattern[1:]
	}
	return pattern[1:], pattern[0] == b
}

// matchSet reports whether b is in the set that starts after its opening bracket.
// It returns the pattern after the closing bracket. A set without one goes on
// until the end of the pattern, as in Redis.
func matchSet(pattern string, b byte) (rest string, ok bool) {
	negated := pattern != "" && pattern[0] == '^'
	if negated {
		pattern = pattern[1:]
	}
	found := false
	for pattern != "" && pattern[0] != ']' {
		if pattern[0] == '\\' && len(pattern) > 1 {
			found = found || pattern[1] == b
			pattern = pattern[2:]
			continue
		}
		low, high := pattern[0], pattern[0]
		pattern = pattern[1:]
		if len(pattern) > 1 && pattern[0] == '-' {
			high = pattern[1]
			pattern = pattern[2:]
		}
		found = found || min(low, high) <= b && b <= max(low, high)
	}
	if pattern != "" {
		pattern = pattern[1:]
	}
	return pattern, found != negated
}
