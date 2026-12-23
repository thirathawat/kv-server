package resp

import (
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadRequest(t *testing.T) {
	long := strings.Repeat("x", 200_000)
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"arguments", "*2\r\n$3\r\nGET\r\n$1\r\nk\r\n", []string{"GET", "k"}},
		{"empty argument", "*2\r\n$4\r\nECHO\r\n$0\r\n\r\n", []string{"ECHO", ""}},
		{"line break and zero byte in argument", "*1\r\n$4\r\na\r\n\x00\r\n", []string{"a\r\n\x00"}},
		{"argument larger than the read buffer", "*1\r\n$200000\r\n" + long + "\r\n", []string{long}},
		{"empty requests before it", "*0\r\n*0\r\n*1\r\n$4\r\nPING\r\n", []string{"PING"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewReader(iotest.HalfReader(strings.NewReader(tt.input))).ReadRequest(MaxLimits)
			if err != nil {
				t.Fatalf("ReadRequest() error = %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ReadRequest() = %.80q, want %.80q", got, tt.want)
			}
		})
	}
}

func TestReadRequestInSequence(t *testing.T) {
	r := NewReader(strings.NewReader("*1\r\n$1\r\na\r\n*1\r\n$1\r\nb\r\n"))
	for _, want := range []string{"a", "b"} {
		got, err := r.ReadRequest(MaxLimits)
		if err != nil {
			t.Fatalf("ReadRequest() error = %v", err)
		}
		if !slices.Equal(got, []string{want}) {
			t.Errorf("ReadRequest() = %q, want [%q]", got, want)
		}
	}
	if _, err := r.ReadRequest(MaxLimits); !errors.Is(err, io.EOF) {
		t.Errorf("ReadRequest() after the last request: error = %v, want io.EOF", err)
	}
}

func TestReadRequestRejectsMalformedInput(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"plain text", "PING\r\n"},
		{"HTTP request", "POST / HTTP/1.1\r\n"},
		{"argument count is not a number", "*x\r\n"},
		{"argument count is negative", "*-1\r\n"},
		{"argument count has a sign", "*+1\r\n$1\r\na\r\n"},
		{"argument count is missing", "*\r\n"},
		{"too many arguments", "*1048577\r\n"},
		{"argument count without carriage return", "*1\n$1\r\na\r\n"},
		{"argument is not a bulk string", "*1\r\n:1\r\n"},
		{"argument length is negative", "*1\r\n$-1\r\n"},
		{"argument longer than its length", "*1\r\n$1\r\nab\r\n"},
		{"length line without end", "*" + strings.Repeat("1", 1<<20)},
		{"argument shorter than its length", "*2\r\n$3\r\nab\r\n$1\r\nc\r\n"},
		{"argument too large", "*1\r\n$536870913\r\n"},
		{"arguments too large together", "*2\r\n$1\r\na\r\n$536870912\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := NewReader(strings.NewReader(tt.input)).ReadRequest(MaxLimits); !errors.Is(err, ErrProtocol) {
				t.Errorf("ReadRequest() = %q, %v, want ErrProtocol", got, err)
			}
		})
	}
}

func TestReadRequestReportsInputThatEndsEarly(t *testing.T) {
	complete := "*2\r\n$3\r\nGET\r\n$1\r\nk\r\n"
	for length := 1; length < len(complete); length++ {
		input := complete[:length]
		if got, err := NewReader(strings.NewReader(input)).ReadRequest(MaxLimits); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("ReadRequest() of %q = %q, %v, want io.ErrUnexpectedEOF", input, got, err)
		}
	}
}

func TestReadRequestReturnsReadError(t *testing.T) {
	errBroken := errors.New("broken connection")
	for _, received := range []string{"", "*1\r\n", "*1\r\n$4\r\nPI", "*1\r\n$4\r\nPING\r"} {
		input := io.MultiReader(strings.NewReader(received), iotest.ErrReader(errBroken))
		if got, err := NewReader(input).ReadRequest(MaxLimits); !errors.Is(err, errBroken) {
			t.Errorf("ReadRequest() after %q = %q, %v, want the read error", received, got, err)
		}
	}
}

func TestReadRequestAllocatesOnlyForReceivedData(t *testing.T) {
	const announced = "*1048576\r\n$536870912\r\nshort"
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := NewReader(strings.NewReader(announced)).ReadRequest(MaxLimits)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("ReadRequest() error = %v, want io.ErrUnexpectedEOF", err)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
		t.Errorf("ReadRequest() allocated %d bytes for a short request, want at most 1 MiB", got)
	}
}
