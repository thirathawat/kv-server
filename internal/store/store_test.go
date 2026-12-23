package store

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"
)

func TestGetReturnsLatestValue(t *testing.T) {
	s, _ := newTestStore(t)
	if got, ok := s.Get("k"); ok {
		t.Errorf(`Get("k") of an empty store = %q, true, want no value`, got)
	}
	for _, want := range []string{"first", "", "a\r\n\x00"} {
		mustSet(t, s, "k", want, SetOptions{})
		if got, ok := s.Get("k"); !ok || got != want {
			t.Errorf(`Get("k") = %q, %t, want %q, true`, got, ok, want)
		}
	}
}

func TestSetCondition(t *testing.T) {
	tests := []struct {
		name      string
		condition Condition
		exists    bool
		want      bool
	}{
		{"always, missing key", Always, false, true},
		{"always, existing key", Always, true, true},
		{"if missing, missing key", IfMissing, false, true},
		{"if missing, existing key", IfMissing, true, false},
		{"if present, missing key", IfPresent, false, false},
		{"if present, existing key", IfPresent, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestStore(t)
			if tt.exists {
				mustSet(t, s, "k", "old", SetOptions{})
			}
			before, existed := s.Get("k")
			if got, err := s.Set("k", "new", SetOptions{Condition: tt.condition}); got != tt.want || err != nil {
				t.Errorf("Set() = %t, %v, want %t", got, err, tt.want)
			}
			wantValue, wantExists := "new", true
			if !tt.want {
				wantValue, wantExists = before, existed
			}
			if got, ok := s.Get("k"); got != wantValue || ok != wantExists {
				t.Errorf("Get() after Set() = %q, %t, want %q, %t", got, ok, wantValue, wantExists)
			}
		})
	}
}

func TestSetManyKeepsLastValueOfRepeatedKey(t *testing.T) {
	s, _ := newTestStore(t)
	mustSetMany(t, s, []Pair{{"a", "1"}, {"b", "2"}, {"a", "3"}})
	want := []Lookup{{Value: "3", Found: true}, {}, {Value: "2", Found: true}}
	if got := s.GetMany([]string{"a", "missing", "b"}); !slices.Equal(got, want) {
		t.Errorf("GetMany() = %v, want %v", got, want)
	}
}

func TestDeleteAndCount(t *testing.T) {
	s, _ := newTestStore(t)
	mustSetMany(t, s, []Pair{{"a", ""}, {"b", ""}, {"c", ""}})
	if got := s.Count([]string{"a", "a", "missing", "b"}); got != 3 {
		t.Errorf("Count() = %d, want 3, with the repeated key counted twice", got)
	}
	if got, err := s.Delete([]string{"a", "a", "missing", "b"}); got != 2 || err != nil {
		t.Errorf("Delete() = %d, %v, want 2", got, err)
	}
	if got := s.Len(); got != 1 {
		t.Errorf("Len() after Delete() = %d, want 1", got)
	}
	if _, ok := s.Get("c"); !ok {
		t.Error(`Get("c") found nothing, want the key that wasn't deleted`)
	}
}

func TestIncrement(t *testing.T) {
	tests := []struct {
		name    string
		value   string // Not set if empty.
		delta   int64
		want    int64
		wantErr error
	}{
		{"missing key", "", 5, 5, nil},
		{"negative delta", "10", -15, -5, nil},
		{"largest result", "9223372036854775806", 1, math.MaxInt64, nil},
		{"smallest result", "-9223372036854775807", -1, math.MinInt64, nil},
		{"above the largest", "9223372036854775807", 1, 0, ErrOverflow},
		{"below the smallest", "-9223372036854775808", -1, 0, ErrOverflow},
		{"text", "ten", 1, 0, ErrNotInteger},
		{"number out of range", "9223372036854775808", 1, 0, ErrNotInteger},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestStore(t)
			wantValue := strconv.FormatInt(tt.want, 10)
			if tt.value != "" {
				mustSet(t, s, "k", tt.value, SetOptions{})
			}
			if tt.wantErr != nil {
				wantValue = tt.value
			}
			got, err := s.Increment("k", tt.delta)
			if got != tt.want || !errors.Is(err, tt.wantErr) {
				t.Errorf("Increment(%d) = %d, %v, want %d, %v", tt.delta, got, err, tt.want, tt.wantErr)
			}
			if value, _ := s.Get("k"); value != wantValue {
				t.Errorf("Get() after Increment() = %q, want %q", value, wantValue)
			}
		})
	}
}

func TestIncrementIsAtomic(t *testing.T) {
	const writers, increments = 8, 500
	s, _ := newTestStore(t)
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range increments {
				if _, err := s.Increment("k", 1); err != nil {
					t.Errorf("Increment() error = %v", err)
				}
			}
		})
	}
	wg.Wait()
	if got, _ := s.Get("k"); got != strconv.Itoa(writers*increments) {
		t.Errorf("Get() = %s, want %d", got, writers*increments)
	}
}

func TestParseInteger(t *testing.T) {
	for text, want := range map[string]int64{"0": 0, "-1": -1, "42": 42} {
		if got, err := ParseInteger(text); got != want || err != nil {
			t.Errorf("ParseInteger(%q) = %d, %v, want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"", "+1", "01", "-0", " 1", "1 ", "1.0", "0x1", "1_000"} {
		if got, err := ParseInteger(text); !errors.Is(err, ErrNotInteger) {
			t.Errorf("ParseInteger(%q) = %d, %v, want ErrNotInteger", text, got, err)
		}
	}
}
