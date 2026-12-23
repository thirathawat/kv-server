package journal

import (
	"bufio"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

// Kind is what a change does to its key.
type Kind byte

// The kinds of changes. Journals on disk have these numbers.
const (
	// Set replaces Value and ExpiresAt.
	Set Kind = 1
	// SetExpiry replaces ExpiresAt.
	SetExpiry Kind = 2
	// Delete removes the key.
	Delete Kind = 3
)

// Change is a change to one key. The journal keeps Value and ExpiresAt only for the
// kinds that use them, and doesn't interpret them.
type Change struct {
	Kind      Kind
	Key       string
	Value     string
	ExpiresAt int64
}

func (c Change) appendTo(b []byte) []byte {
	b = append(b, byte(c.Kind))
	b = appendString(b, c.Key)
	if c.Kind == Set {
		b = appendString(b, c.Value)
	}
	if c.Kind != Delete {
		b = binary.LittleEndian.AppendUint64(b, uint64(c.ExpiresAt))
	}
	return b
}

func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

var errInvalidChange = errors.New("invalid change")

// decodeChange reads the change at the start of b and returns the bytes after it.
func decodeChange(b []byte) (change Change, rest []byte, err error) {
	change.Kind = Kind(b[0])
	if change.Kind < Set || change.Kind > Delete {
		return Change{}, nil, errInvalidChange
	}
	var ok bool
	if change.Key, rest, ok = cutString(b[1:]); !ok {
		return Change{}, nil, errInvalidChange
	}
	if change.Kind == Set {
		if change.Value, rest, ok = cutString(rest); !ok {
			return Change{}, nil, errInvalidChange
		}
	}
	if change.Kind != Delete {
		if len(rest) < 8 {
			return Change{}, nil, errInvalidChange
		}
		change.ExpiresAt = int64(binary.LittleEndian.Uint64(rest))
		rest = rest[8:]
	}
	return change, rest, nil
}

func cutString(b []byte) (s string, rest []byte, ok bool) {
	length, size := binary.Uvarint(b)
	if size <= 0 || length > uint64(len(b)-size) {
		return "", nil, false
	}
	b = b[size:]
	return string(b[:length]), b[length:], true
}

// A file starts with fileHeader, which includes the version of the format. Records
// follow, each with one batch of changes as its payload. A record starts with three
// 32-bit little-endian numbers: the length of the payload, its checksum, and the
// checksum of the first two. The last one makes the length safe to rely on, to tell
// a record that a crash cut short from a damaged one.
const (
	fileHeader       = "KVSERV01"
	recordHeaderSize = 12
)

var checksumTable = crc32.MakeTable(crc32.Castagnoli)

func encodeBatch(batch []Change) []byte {
	var payload []byte
	for _, change := range batch {
		payload = change.appendTo(payload)
	}
	return appendRecord(nil, payload)
}

func appendRecord(b, payload []byte) []byte {
	start := len(b)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(payload)))
	b = binary.LittleEndian.AppendUint32(b, crc32.Checksum(payload, checksumTable))
	b = binary.LittleEndian.AppendUint32(b, crc32.Checksum(b[start:], checksumTable))
	return append(b, payload...)
}

var (
	errUnknownFormat = errors.New("not a journal of this version of the server")
	errIncomplete    = errors.New("incomplete batch")
	errDamaged       = errors.New("damaged: its checksum doesn't match")
)

type recordReader struct {
	buffered *bufio.Reader
	offset   int64
	size     int64
}

// newRecordReader reads the header of a file that has size bytes.
func newRecordReader(file io.Reader, size int64) (*recordReader, error) {
	r := &recordReader{buffered: bufio.NewReader(file), size: size}
	if size < int64(len(fileHeader)) {
		return nil, errUnknownFormat
	}
	header, err := r.read(int64(len(fileHeader)))
	if err != nil {
		return nil, err
	}
	if string(header) != fileHeader {
		return nil, errUnknownFormat
	}
	return r, nil
}

// next returns the payload of the next record, or io.EOF after the last one. The
// error is errIncomplete if a crash can have left the record that way: the file
// ends inside the record, or the record is damaged and at most zeros follow it.
func (r *recordReader) next() ([]byte, error) {
	if r.offset == r.size {
		return nil, io.EOF
	}
	if r.size-r.offset < recordHeaderSize {
		return nil, errIncomplete
	}
	header, err := r.read(recordHeaderSize)
	if err != nil {
		return nil, err
	}
	if crc32.Checksum(header[:8], checksumTable) != binary.LittleEndian.Uint32(header[8:]) {
		return nil, r.damage()
	}
	length := int64(binary.LittleEndian.Uint32(header))
	if length > r.size-r.offset {
		return nil, errIncomplete
	}
	payload, err := r.read(length)
	if err != nil {
		return nil, err
	}
	if crc32.Checksum(payload, checksumTable) != binary.LittleEndian.Uint32(header[4:]) {
		return nil, r.damage()
	}
	return payload, nil
}

// read returns the next length bytes, which the file is known to have.
func (r *recordReader) read(length int64) ([]byte, error) {
	b := make([]byte, length)
	n, err := io.ReadFull(r.buffered, b)
	r.offset += int64(n)
	return b, err
}

// damage returns the error for a damaged record that ends at the current offset.
func (r *recordReader) damage() error {
	for {
		b, err := r.buffered.ReadByte()
		if errors.Is(err, io.EOF) {
			return errIncomplete
		}
		if err != nil {
			return err
		}
		if b != 0 {
			return errDamaged
		}
	}
}
