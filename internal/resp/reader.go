// Package resp reads requests and writes replies in version 2 of the Redis
// serialization protocol (RESP).
package resp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// ErrProtocol reports that the input isn't a valid request.
var ErrProtocol = errors.New("protocol error")

// Limits are the largest request that a reader accepts.
type Limits struct {
	Arguments int // Including the command name.
	Size      int // Total bytes in the arguments.
}

// MaxLimits are the limits for clients that the server trusts.
var MaxLimits = Limits{Arguments: 1024 * 1024, Size: 512 << 20}

// Reader reads requests from a client.
type Reader struct {
	buffered *bufio.Reader
}

// NewReader returns a reader of the requests in r. It can read ahead of the
// request that it returns.
func NewReader(r io.Reader) *Reader {
	return &Reader{buffered: bufio.NewReader(r)}
}

// ReadRequest returns the next request: a command name and its arguments. It
// skips empty requests, so the result has at least one element. A request over
// limits is a protocol error. The error is io.EOF if the input ends between
// requests, and wraps io.ErrUnexpectedEOF if it ends inside one. Don't call
// ReadRequest again after an error, because it could take the rest of a broken
// request for a new one.
func (r *Reader) ReadRequest(limits Limits) ([]string, error) {
	for {
		if _, err := r.buffered.Peek(1); err != nil {
			return nil, err
		}
		count, err := r.readLength('*', limits.Arguments)
		if err != nil {
			return nil, fmt.Errorf("read argument count: %w", err)
		}
		if count > 0 {
			return r.readArguments(count, limits.Size)
		}
	}
}

func (r *Reader) readArguments(count, maxSize int) ([]string, error) {
	const initialCapacity = 16 // The client announces count, so don't trust it with memory.
	arguments := make([]string, 0, min(count, initialCapacity))
	remaining := maxSize
	for range count {
		size, err := r.readLength('$', remaining)
		if err != nil {
			return nil, fmt.Errorf("read argument length: %w", err)
		}
		argument, err := r.readArgument(size)
		if err != nil {
			return nil, fmt.Errorf("read argument: %w", err)
		}
		remaining -= size
		arguments = append(arguments, argument)
	}
	return arguments, nil
}

// readLength reads a line that has a type marker and a number from 0 to limit.
func (r *Reader) readLength(marker byte, limit int) (int, error) {
	line, err := r.buffered.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return 0, fmt.Errorf("%w: line is too long", ErrProtocol)
	}
	if err != nil {
		return 0, unexpectedEnd(err)
	}
	if line[0] != marker {
		return 0, fmt.Errorf("%w: expected '%c', got %q", ErrProtocol, marker, line[0])
	}
	digits, ok := bytes.CutSuffix(line[1:], []byte("\r\n"))
	if !ok {
		return 0, fmt.Errorf("%w: line doesn't end with CRLF", ErrProtocol)
	}
	length, err := strconv.ParseUint(string(digits), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid length", ErrProtocol)
	}
	if length > uint64(limit) {
		return 0, fmt.Errorf("%w: length is over the limit", ErrProtocol)
	}
	return int(length), nil
}

// readArgument reads size bytes and the line break after them.
func (r *Reader) readArgument(size int) (string, error) {
	const initialCapacity = 64 << 10 // The client announces size, so don't trust it with memory.
	argument := make([]byte, 0, min(size, initialCapacity))
	for len(argument) < size {
		if len(argument) == cap(argument) {
			argument = append(make([]byte, 0, min(size, 2*cap(argument))), argument...)
		}
		received := len(argument)
		argument = argument[:cap(argument)]
		if _, err := io.ReadFull(r.buffered, argument[received:]); err != nil {
			return "", unexpectedEnd(err)
		}
	}
	var end [2]byte
	if _, err := io.ReadFull(r.buffered, end[:]); err != nil {
		return "", unexpectedEnd(err)
	}
	if end != [2]byte{'\r', '\n'} {
		return "", fmt.Errorf("%w: argument doesn't end with CRLF", ErrProtocol)
	}
	return string(argument), nil
}

// unexpectedEnd replaces io.EOF, which would mean that the input ended between
// requests.
func unexpectedEnd(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
