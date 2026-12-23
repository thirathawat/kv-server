package store

import (
	"strings"
	"testing"
	"time"
)

func TestMatches(t *testing.T) {
	tests := []struct {
		pattern, text string
		want          bool
	}{
		{"", "", true},
		{"", "a", false},
		{"key", "key", true},
		{"key", "keys", false},
		{"key", "Key", false},
		{"*", "", true},
		{"user:*", "user:1/a", true},
		{"user:*", "users", false},
		{"*:1", "user:1:1", true},
		{"a*b*c", "a-b-b-c", true},
		{"a*b*c", "a-c-b", false},
		{"**a", "ba", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"[ab]c", "bc", true},
		{"[ab]c", "cc", false},
		{"[^ab]c", "cc", true},
		{"[^ab]c", "ac", false},
		{"[a-c]", "b", true},
		{"[c-a]", "b", true},
		{"[a-c]", "d", false},
		{"[a-c]", "", false},
		{"[-a]", "-", true},
		{"[*-]", "?", true}, // The range goes from * to ], and the set has no end, as in Redis.
		{`[\]]`, "]", true},
		{"[]", "a", false},
		{"[ab", "b", true},
		{`\*`, "*", true},
		{`\*`, "a", false},
		{`a\`, `a\`, true},
		{"\xff?", "\xff\x00", true},
	}
	for _, tt := range tests {
		if got := matches(tt.pattern, tt.text); got != tt.want {
			t.Errorf("matches(%q, %q) = %t, want %t", tt.pattern, tt.text, got, tt.want)
		}
	}
}

func TestMatchesStaysFastWithManyStars(t *testing.T) {
	done := make(chan bool, 1)
	go func() {
		done <- matches(strings.Repeat("a*", 50)+"b", strings.Repeat("a", 10_000))
	}()
	select {
	case got := <-done:
		if got {
			t.Error("matches() = true, want false")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("matches() takes too long")
	}
}
