package resp

import (
	"strconv"
	"strings"
)

// Value is a reply, or a part of one.
type Value interface {
	// AppendTo appends the encoded value to b and returns the extended slice.
	AppendTo(b []byte) []byte
}

// SimpleString is a short status, such as OK. It can't have line breaks.
type SimpleString string

// Error is an error message that starts with an uppercase code, such as ERR.
type Error string

// Integer is a signed number.
type Integer int64

// BulkString is a string of any bytes.
type BulkString string

// Null is the absence of a value.
type Null struct{}

// Array is a list of values.
type Array []Value

// AppendTo implements Value.
func (s SimpleString) AppendTo(b []byte) []byte {
	return appendLine(b, '+', string(s))
}

// lineBreakReplacer keeps text from a client inside the line of an error.
var lineBreakReplacer = strings.NewReplacer("\r", " ", "\n", " ")

// AppendTo implements Value. It replaces line breaks with spaces, because an
// error ends at the first one.
func (e Error) AppendTo(b []byte) []byte {
	return appendLine(b, '-', lineBreakReplacer.Replace(string(e)))
}

// AppendTo implements Value.
func (i Integer) AppendTo(b []byte) []byte {
	return appendLine(b, ':', strconv.FormatInt(int64(i), 10))
}

// AppendTo implements Value.
func (s BulkString) AppendTo(b []byte) []byte {
	b = appendLine(b, '$', strconv.Itoa(len(s)))
	b = append(b, s...)
	return append(b, "\r\n"...)
}

// AppendTo implements Value.
func (Null) AppendTo(b []byte) []byte {
	return appendLine(b, '$', "-1")
}

// AppendTo implements Value.
func (a Array) AppendTo(b []byte) []byte {
	b = appendLine(b, '*', strconv.Itoa(len(a)))
	for _, value := range a {
		b = value.AppendTo(b)
	}
	return b
}

func appendLine(b []byte, marker byte, text string) []byte {
	b = append(b, marker)
	b = append(b, text...)
	return append(b, "\r\n"...)
}
