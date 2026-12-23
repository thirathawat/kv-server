package journal

import (
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const firstJournal = "journal-1"

var testBatches = [][]Change{
	{{Kind: Set, Key: "k", Value: "v", ExpiresAt: 1_800_000_000_000}},
	{{Kind: Set, Key: "", Value: "\x00\r\n", ExpiresAt: 1}, {Kind: Set, Key: "a", Value: ""}},
	{{Kind: SetExpiry, Key: "k", ExpiresAt: -5}},
	{{Kind: Delete, Key: "k"}, {Kind: Delete, Key: "a"}},
}

// openAndRead opens the journal in dir and returns the changes that it holds.
func openAndRead(dir string) (*Journal, []Change, error) {
	var changes []Change
	j, err := Open(dir, Never, slog.New(slog.DiscardHandler), func(change Change) error {
		changes = append(changes, change)
		return nil
	})
	return j, changes, err
}

func mustOpen(t *testing.T, dir string) (*Journal, []Change) {
	t.Helper()
	j, changes, err := openAndRead(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return j, changes
}

func mustClose(t *testing.T, j *Journal) {
	t.Helper()
	if err := j.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func mustAppend(t *testing.T, j *Journal, batches ...[]Change) {
	t.Helper()
	for _, batch := range batches {
		if err := j.Append(batch); err != nil {
			t.Fatalf("Append() error = %v", err)
		}
	}
}

// writeJournal returns the content of a journal with batches, and the size of the
// file after each batch.
func writeJournal(t *testing.T, batches [][]Change) (content []byte, sizes []int) {
	t.Helper()
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	for _, batch := range batches {
		mustAppend(t, j, batch)
		info, err := os.Stat(filepath.Join(dir, firstJournal))
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, int(info.Size()))
	}
	mustClose(t, j)
	content, err := os.ReadFile(filepath.Join(dir, firstJournal))
	if err != nil {
		t.Fatal(err)
	}
	return content, sizes
}

// dirWith returns a directory with a journal file that has content.
func dirWith(t *testing.T, content []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, firstJournal), content, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOpenReturnsAppendedChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	large := []Change{{Kind: Set, Key: "large", Value: strings.Repeat("x", 1<<20)}}
	j, changes := mustOpen(t, dir)
	if len(changes) != 0 {
		t.Errorf("changes in a new journal = %v, want none", changes)
	}
	mustAppend(t, j, testBatches[:2]...)
	mustClose(t, j)

	j, _ = mustOpen(t, dir)
	mustAppend(t, j, testBatches[2:]...)
	mustAppend(t, j, large)
	mustClose(t, j)

	j, changes = mustOpen(t, dir)
	defer mustClose(t, j)
	if want := append(slices.Concat(testBatches...), large...); !slices.Equal(changes, want) {
		t.Errorf("changes = %.300v, want %.300v", changes, want)
	}
}

func TestOpenCutsOffBatchThatEndsEarly(t *testing.T) {
	content, sizes := writeJournal(t, testBatches)
	for size := len(fileHeader); size < len(content); size++ {
		for _, zeros := range []int{0, 1, 5000} { // After a power loss, unwritten bytes can read as zeros.
			dir := dirWith(t, append(slices.Clone(content[:size]), make([]byte, zeros)...))
			complete := 0
			for complete < len(sizes) && sizes[complete] <= size {
				complete++
			}
			j, got, err := openAndRead(dir)
			if err != nil {
				t.Errorf("Open() with %d of %d bytes and %d zeros: error = %v", size, len(content), zeros, err)
				continue
			}
			want := slices.Concat(testBatches[:complete]...)
			// The zeros can be the bytes that are missing.
			withNext := slices.Concat(testBatches[:min(complete+1, len(testBatches))]...)
			if !slices.Equal(got, want) && (zeros == 0 || !slices.Equal(got, withNext)) {
				t.Errorf("changes with %d of %d bytes and %d zeros = %+v, want %+v", size, len(content), zeros, got, want)
			}
			added := []Change{{Kind: Delete, Key: "after"}}
			mustAppend(t, j, added)
			mustClose(t, j)
			j, reopened := mustOpen(t, dir)
			mustClose(t, j)
			if want := append(got, added...); !slices.Equal(reopened, want) {
				t.Errorf("changes after recovery and Append() = %+v, want %+v", reopened, want)
			}
		}
	}
}

func TestOpenRefusesDamagedJournal(t *testing.T) {
	content, sizes := writeJournal(t, testBatches)
	lastBatch := sizes[len(sizes)-2]
	random := rand.New(rand.NewPCG(1, 2))
	for i := range lastBatch {
		damaged := slices.Clone(content)
		damaged[i] ^= byte(1 << random.IntN(8))
		dir := dirWith(t, damaged)
		if _, changes, err := openAndRead(dir); err == nil {
			t.Errorf("Open() with damaged byte %d returned %+v, want an error", i, changes)
		}
		after, err := os.ReadFile(filepath.Join(dir, firstJournal))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(after, damaged) {
			t.Errorf("Open() changed the journal with damaged byte %d, want it unchanged", i)
		}
	}
}

func TestOpenRefusesUnknownContent(t *testing.T) {
	for name, content := range map[string][]byte{
		"empty file":              {},
		"part of the file header": []byte(fileHeader[:3]),
		"other file":              []byte("something else that isn't a journal"),
		"unknown kind of change":  appendRecord([]byte(fileHeader), []byte{99, 0}),
		"change that ends early":  appendRecord([]byte(fileHeader), []byte{byte(Set), 200}),
	} {
		if _, _, err := openAndRead(dirWith(t, content)); err == nil {
			t.Errorf("Open() with %s succeeded, want an error", name)
		}
	}
}

func TestOpenRefusesDirectoryInUse(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	if _, _, err := openAndRead(dir); err == nil {
		t.Error("Open() of a journal that is open succeeded, want an error")
	}
	mustClose(t, j)
	j, _ = mustOpen(t, dir)
	mustClose(t, j)
}

func TestOpenNeedsParentDirectory(t *testing.T) {
	_, _, err := openAndRead(filepath.Join(t.TempDir(), "missing", "data"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Open() error = %v, want ErrNotExist", err)
	}
}

// Flushing a directory needs permission to read it, so an unreadable parent shows
// whether Open flushes it.
func TestOpenFlushesParentOfNewDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every directory")
	}
	parent := filepath.Join(t.TempDir(), "parent")
	if err := os.Mkdir(parent, 0o300); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openAndRead(filepath.Join(parent, "data") + "/"); !errors.Is(err, os.ErrPermission) {
		t.Errorf("Open() error = %v, want ErrPermission from the flush of the parent", err)
	}
	if err := os.Chmod(parent, 0o700); err != nil { // Lets the test remove the directory.
		t.Fatal(err)
	}
}

// After a crash, the end of the journal might be only in memory.
func TestSyncFlushesChangesFromBeforeOpen(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	mustAppend(t, j, []Change{{Kind: Delete, Key: "k"}})
	mustClose(t, j)
	j, _ = mustOpen(t, dir)
	if err := j.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(); err == nil {
		t.Error("first Sync() after Open() did nothing, want a flush, which fails for a closed file")
	}
}

// openPipe returns a file that accepts writes, but can't flush them to disk.
func openPipe(t *testing.T) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	return writer
}

func TestCloseFlushes(t *testing.T) {
	lock, err := lockDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j := &Journal{file: openPipe(t), lock: lock, policy: EverySecond}
	mustAppend(t, j, testBatches[0])
	if err := j.Close(); err == nil {
		t.Error("Close() did no flush, want one, which fails for a pipe")
	}
}

func TestSyncPolicyDecidesWhenFlushFails(t *testing.T) {
	for _, tc := range []struct {
		policy          SyncPolicy
		appendFails     bool
		laterFlushFails bool
	}{
		{Always, true, false},
		{EverySecond, false, true},
		{Never, false, true},
	} {
		j := &Journal{file: openPipe(t), policy: tc.policy}
		if err := j.Append([]Change{{Kind: Delete, Key: "k"}}); (err != nil) != tc.appendFails {
			t.Errorf("policy %d: Append() error = %v, want an error: %t", tc.policy, err, tc.appendFails)
		}
		if err := j.Sync(); (err != nil) != tc.laterFlushFails {
			t.Errorf("policy %d: Sync() error = %v, want an error: %t", tc.policy, err, tc.laterFlushFails)
		}
	}
}

func TestAppendReportsFailedWrite(t *testing.T) {
	j, _ := mustOpen(t, t.TempDir())
	mustClose(t, j)
	if err := j.Append(testBatches[0]); err == nil {
		t.Error("Append() to a closed journal succeeded, want an error")
	}
}

func TestSyncPolicyText(t *testing.T) {
	for text, want := range map[string]SyncPolicy{"everysec": EverySecond, "always": Always, "no": Never} {
		var got SyncPolicy
		if err := got.UnmarshalText([]byte(text)); err != nil || got != want {
			t.Errorf("UnmarshalText(%q) = %v, %v, want %v", text, got, err, want)
		}
		if encoded, err := want.MarshalText(); err != nil || string(encoded) != text {
			t.Errorf("MarshalText() = %q, %v, want %q", encoded, err, text)
		}
	}
	var policy SyncPolicy
	if err := policy.UnmarshalText([]byte("sometimes")); err == nil {
		t.Error(`UnmarshalText("sometimes") succeeded, want an error`)
	}
}
