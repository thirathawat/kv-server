package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func directorySize(t *testing.T, dir string) int64 {
	t.Helper()
	var size int64
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil && !entry.IsDir() {
			size += info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return size
}

func TestCompactKeepsStateInLessSpace(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	mustSet(t, s, "expires", "v", SetOptions{TTLMillis: 1 << 40})
	value := strings.Repeat("x", 1<<20)
	for i := range 70 {
		mustSet(t, s, fmt.Sprint("k", i%3), value, SetOptions{})
	}
	s.compact(t.Context())
	mustSet(t, s, "after", "v", SetOptions{})
	want := contents(s)
	closeStore(t, s)
	if got := directorySize(t, dir); got > 4<<20 {
		t.Errorf("size of the directory = %d bytes, want about 3 MiB", got)
	}
	s = openStore(t, dir)
	if got := contents(s); !maps.Equal(got, want) {
		t.Errorf("%d reopened keys differ from the %d keys before", len(got), len(want))
	}
	closeStore(t, s)
}

func TestCompactEmptiesDirectoryOfEmptyStore(t *testing.T) {
	dir := t.TempDir()
	s := openLargeStore(t, dir)
	if _, err := s.Delete([]string{"k"}); err != nil {
		t.Fatal(err)
	}
	s.compact(t.Context())
	closeStore(t, s)
	if got := directorySize(t, dir); got > 1<<10 {
		t.Errorf("size of the directory = %d bytes, want less than 1 KiB", got)
	}
}

// openLargeStore returns a store whose journal needs compaction.
func openLargeStore(t *testing.T, dir string) *Store {
	t.Helper()
	s := openStore(t, dir)
	value := strings.Repeat("x", 1<<20)
	for range 64 {
		mustSet(t, s, "k", value, SetOptions{})
	}
	return s
}

func TestFailedSnapshotFailsStore(t *testing.T) {
	dir := t.TempDir()
	s := openLargeStore(t, dir)
	if err := os.Mkdir(filepath.Join(dir, "snapshot-2.tmp"), 0o700); err != nil { // In the way of the new file.
		t.Fatal(err)
	}
	s.compact(t.Context())
	if err := s.Close(); s.failure == nil || !errors.Is(err, s.failure) {
		t.Errorf("Close() error = %v, want the reason of the failed snapshot", err)
	}
}

func TestShutdownDuringSnapshotIsNoFailure(t *testing.T) {
	s := openLargeStore(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.compact(ctx)
	closeStore(t, s)
}

func TestFailedStoreIsNotCompacted(t *testing.T) {
	dir := t.TempDir()
	s := openLargeStore(t, dir)
	s.fail(errors.New("write failed"))
	s.compact(t.Context())
	if _, err := os.Stat(filepath.Join(dir, "journal-2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat(journal-2) error = %v, want ErrNotExist", err)
	}
}

// A write right after a failed rotation must not hide the reason.
func TestFailedRotationFailsStoreAtOnce(t *testing.T) {
	s := openLargeStore(t, t.TempDir())
	if err := s.journal.Close(); err != nil {
		t.Fatal(err)
	}
	s.rotateJournal()
	if s.failure == nil {
		t.Error("store accepts changes after a failed rotation, want a failure")
	}
}

func TestMaintainCompactsDuringWrites(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	ctx, cancel := context.WithCancel(t.Context())
	maintained := make(chan struct{})
	go func() {
		defer close(maintained)
		s.Maintain(ctx)
	}()

	value := strings.Repeat("x", 1<<20)
	written := 0
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); written++ {
		mustSet(t, s, fmt.Sprint("large", written%4), value, SetOptions{})
		mustSet(t, s, fmt.Sprint("small", written), "v", SetOptions{})
		if written > 70 {
			time.Sleep(10 * time.Millisecond)
		}
		if written%20 == 0 && written > 70 && directorySize(t, dir) < 64<<20 {
			break
		}
	}
	cancel()
	<-maintained
	want := contents(s)
	closeStore(t, s)
	if got := directorySize(t, dir); got >= 64<<20 {
		t.Errorf("size of the directory after %d MiB of writes = %d bytes, want less than 64 MiB", written, got)
	}
	s = openStore(t, dir)
	if got := contents(s); !maps.Equal(got, want) {
		t.Errorf("%d reopened keys differ from the %d keys before", len(got), len(want))
	}
	closeStore(t, s)
}
