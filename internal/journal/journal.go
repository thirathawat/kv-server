// Package journal saves changes to disk, so that they can be repeated after a restart.
package journal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

// SyncPolicy says when changes are flushed to disk, so that they survive a power
// loss. A crash of only the process loses no change under any policy.
type SyncPolicy int

// The sync policies.
const (
	EverySecond SyncPolicy = iota // The owner of the journal calls Sync every second.
	Always                        // Append returns after the flush.
	Never                         // The operating system decides.
)

var syncPolicyNames = []string{EverySecond: "everysec", Always: "always", Never: "no"}

// MarshalText implements encoding.TextMarshaler.
func (p SyncPolicy) MarshalText() ([]byte, error) {
	return []byte(syncPolicyNames[p]), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (p *SyncPolicy) UnmarshalText(text []byte) error {
	for policy, name := range syncPolicyNames {
		if name == string(text) {
			*p = SyncPolicy(policy)
			return nil
		}
	}
	return fmt.Errorf("must be one of %s", strings.Join(syncPolicyNames, ", "))
}

// lockName is the name of a file that is locked while the journal is open.
const lockName = "lock"

// Journal is an open journal. Don't call its methods at the same time, except that
// Sync can run at the same time as any method but Close, and Append at the same time
// as SaveSnapshot.
//
// The changes are in numbered journal files. A snapshot with the same number as a
// journal file replaces all changes before that file.
type Journal struct {
	dir      string
	policy   SyncPolicy
	lock     *os.File
	unsynced atomic.Bool

	// mu keeps Rotate from replacing file while Sync flushes it.
	mu   sync.Mutex
	file *os.File
	// sequence is the number of file.
	sequence int
	// syncFailure is the error of the first failed flush. A later flush can succeed
	// although the changes are lost.
	syncFailure error

	// size is the number of bytes in the journal files since the last snapshot.
	size         int64
	snapshotSize int64
}

// Open opens the journal in dir and passes its changes to apply in order. It
// creates the directory and the journal if they don't exist, but not the parent
// directory. After a crash, the changes might be only in memory, so call Sync.
//
// If the journal ends with an incomplete batch, which a crash can leave, Open logs
// a warning and cuts the batch off. It returns an error for damage anywhere else,
// and if the journal is already open.
func Open(dir string, policy SyncPolicy, logger *slog.Logger, apply func(Change) error) (*Journal, error) {
	if err := createDirectory(dir); err != nil {
		return nil, err
	}
	lock, err := lockDirectory(dir)
	if err != nil {
		return nil, err
	}
	j := &Journal{dir: dir, policy: policy, lock: lock}
	if err := j.load(logger, apply); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	j.unsynced.Store(true)
	return j, nil
}

// Append saves a batch of changes. After a crash, the journal has either all or
// none of them. After an error, it's unknown whether the batch was saved, so don't
// append to the journal again.
func (j *Journal) Append(batch []Change) error {
	record := encodeBatch(batch)
	if _, err := j.file.Write(record); err != nil {
		return err
	}
	j.size += int64(len(record))
	if j.policy == Always {
		return j.file.Sync()
	}
	j.unsynced.Store(true)
	return nil
}

// Sync flushes changes that might be only in memory to disk. After an error, changes
// might be lost, so every later Sync, Rotate, and Close returns it too.
func (j *Journal) Sync() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.syncFile()
}

func (j *Journal) syncFile() error {
	if j.syncFailure == nil && j.unsynced.Swap(false) {
		j.syncFailure = j.file.Sync()
	}
	return j.syncFailure
}

// Close flushes the appended changes to disk and closes the journal.
func (j *Journal) Close() error {
	return errors.Join(j.Sync(), j.file.Close(), j.lock.Close())
}

// minCompactionSize is the size of changes, in bytes, that takes little enough disk
// space and time to load that a snapshot isn't worthwhile.
const minCompactionSize = 64 << 20

// NeedsCompaction reports whether the changes since the last snapshot take up more
// space than a new snapshot probably would. To compact the journal, call Rotate and
// then SaveSnapshot.
func (j *Journal) NeedsCompaction() bool {
	return j.size >= max(minCompactionSize, j.snapshotSize)
}

// Rotate continues the journal in a new file. The caller must then save the state
// at this point with SaveSnapshot. After an error, don't use the journal again.
func (j *Journal) Rotate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	// Only the last file can end early after a crash, so flush this one first.
	if err := errors.Join(j.syncFile(), j.file.Close()); err != nil {
		return err
	}
	j.size = 0
	return j.startFile(j.sequence + 1)
}

// SaveSnapshot saves changes that create the state at the last call of Rotate, and
// removes the files that they replace. If ctx is canceled, it returns the error of
// ctx, and the journal still has the earlier changes. Don't call Rotate meanwhile.
func (j *Journal) SaveSnapshot(ctx context.Context, state []Change) error {
	path := filepath.Join(j.dir, snapshotName(j.sequence))
	err := createFile(path, func(w *bufio.Writer) error {
		for _, change := range state {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := w.Write(encodeBatch([]Change{change})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	j.snapshotSize = info.Size()
	found, err := findFiles(j.dir)
	if err != nil {
		return err
	}
	return removeFiles(j.dir, found.obsolete)
}

func createDirectory(dir string) error {
	err := os.Mkdir(dir, 0o700)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(filepath.Clean(dir)))
}

// lockDirectory keeps other processes from using dir until the returned file
// closes.
func lockDirectory(dir string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		err = fmt.Errorf("%s is in use by another server", dir)
	}
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

// load applies the saved changes and opens the last journal file for more.
func (j *Journal) load(logger *slog.Logger, apply func(Change) error) error {
	found, err := findFiles(j.dir)
	if err != nil {
		return err
	}
	if found.snapshot != 0 {
		size, err := readFile(filepath.Join(j.dir, snapshotName(found.snapshot)), apply)
		if err != nil {
			return err
		}
		j.snapshotSize = size
	}
	last := len(found.journals) - 1
	for i, sequence := range found.journals {
		path := filepath.Join(j.dir, journalName(sequence))
		size, err := readFile(path, apply)
		if errors.Is(err, errIncomplete) && i == last {
			logger.Warn("cut off the incomplete last batch of the journal", "file", path, "offset", size)
			err = truncateFile(path, size)
		}
		if err != nil {
			return err
		}
		j.size += size
	}
	if err := removeFiles(j.dir, found.obsolete); err != nil {
		return err
	}
	if len(found.journals) == 0 {
		return j.startFile(1)
	}
	return j.openFile(found.journals[last])
}

// readFile applies the changes in a file and returns the size of its complete
// batches together with the file header.
func readFile(path string, apply func(Change) error) (size int64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	records, err := newRecordReader(file, info.Size())
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", path, err)
	}
	for {
		start := records.offset
		payload, err := records.next()
		if errors.Is(err, io.EOF) {
			return start, nil
		}
		if err == nil {
			err = applyBatch(payload, apply)
		}
		if err != nil {
			return start, fmt.Errorf("read %s: batch at byte %d: %w", path, start, err)
		}
	}
}

func applyBatch(payload []byte, apply func(Change) error) error {
	for len(payload) > 0 {
		change, rest, err := decodeChange(payload)
		if err != nil {
			return err
		}
		if err := apply(change); err != nil {
			return err
		}
		payload = rest
	}
	return nil
}

// startFile creates an empty journal file and makes it the file for new changes.
func (j *Journal) startFile(sequence int) error {
	path := filepath.Join(j.dir, journalName(sequence))
	if err := createFile(path, func(*bufio.Writer) error { return nil }); err != nil {
		return err
	}
	return j.openFile(sequence)
}

func (j *Journal) openFile(sequence int) error {
	file, err := os.OpenFile(filepath.Join(j.dir, journalName(sequence)), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	j.file, j.sequence = file, sequence
	return nil
}
