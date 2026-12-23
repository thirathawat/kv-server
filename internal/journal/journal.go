// Package journal saves changes to disk, so that they can be repeated after a restart.
package journal

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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

const (
	fileName = "journal"
	lockName = "lock"
)

// Journal is an open journal. Don't call Append and Close at the same time as
// each other or themselves. Sync can run at the same time as Append.
type Journal struct {
	file     *os.File
	lock     *os.File
	policy   SyncPolicy
	unsynced atomic.Bool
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
	file, err := openFile(filepath.Join(dir, fileName), logger, apply)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	j := &Journal{file: file, lock: lock, policy: policy}
	j.unsynced.Store(true)
	return j, nil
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

// openFile opens the journal file at path, applies its changes, and leaves it
// ready for more.
func openFile(path string, logger *slog.Logger, apply func(Change) error) (*os.File, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := createFile(path); err != nil {
			return nil, err
		}
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return nil, err
	}
	if err := replay(file, logger, apply); err != nil {
		return nil, errors.Join(fmt.Errorf("read %s: %w", path, err), file.Close())
	}
	return file, nil
}

// createFile creates a journal file without changes. After a crash, the file is
// either complete or doesn't exist.
func createFile(path string) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(file, fileHeader)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

// syncDirectory makes created and renamed files in dir survive a power loss.
func syncDirectory(dir string) error {
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

// replay applies the changes in file and cuts off an incomplete batch at its end.
func replay(file *os.File, logger *slog.Logger, apply func(Change) error) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	records, err := newRecordReader(file, info.Size())
	if err != nil {
		return err
	}
	for {
		start := records.offset
		payload, err := records.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if errors.Is(err, errIncomplete) {
			logger.Warn("cut off the incomplete last batch of the journal", "file", file.Name(), "offset", start, "bytes", info.Size()-start)
			return errors.Join(file.Truncate(start), file.Sync())
		}
		if err != nil {
			return fmt.Errorf("batch at byte %d: %w", start, err)
		}
		if err := applyBatch(payload, apply); err != nil {
			return fmt.Errorf("batch at byte %d: %w", start, err)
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

// Append saves a batch of changes. After a crash, the journal has either all or
// none of them. After an error, it's unknown whether the batch was saved, so don't
// append to the journal again.
func (j *Journal) Append(batch []Change) error {
	var payload []byte
	for _, change := range batch {
		payload = change.appendTo(payload)
	}
	if _, err := j.file.Write(appendRecord(nil, payload)); err != nil {
		return err
	}
	if j.policy == Always {
		return j.file.Sync()
	}
	j.unsynced.Store(true)
	return nil
}

// Sync flushes changes that might be only in memory to disk. After an error, changes
// might be lost, even if a later Sync succeeds.
func (j *Journal) Sync() error {
	if !j.unsynced.Swap(false) {
		return nil
	}
	return j.file.Sync()
}

// Close flushes the appended changes to disk and closes the journal.
func (j *Journal) Close() error {
	return errors.Join(j.Sync(), j.file.Close(), j.lock.Close())
}
