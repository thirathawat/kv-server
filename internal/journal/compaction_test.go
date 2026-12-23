package journal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func set(key, value string) Change {
	return Change{Kind: Set, Key: key, Value: value}
}

func mustRotate(t *testing.T, j *Journal) {
	t.Helper()
	if err := j.Rotate(); err != nil {
		t.Fatalf("Rotate() error = %v", err)
	}
}

func mustSaveSnapshot(t *testing.T, j *Journal, state ...Change) {
	t.Helper()
	if err := j.SaveSnapshot(t.Context(), state); err != nil {
		t.Fatalf("SaveSnapshot() error = %v", err)
	}
}

func fileNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// reopen opens the journal in dir, closes it, and returns its changes.
func reopen(t *testing.T, dir string) []Change {
	t.Helper()
	j, changes := mustOpen(t, dir)
	mustClose(t, j)
	return changes
}

func TestSnapshotReplacesEarlierChanges(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	for i := range 3 {
		mustAppend(t, j, []Change{set("k", fmt.Sprint("old", i))})
		mustRotate(t, j)
		mustAppend(t, j, []Change{set("during", "")})
		mustSaveSnapshot(t, j, set("k", fmt.Sprint("snapshot", i)))
		mustAppend(t, j, []Change{set("after", "")})
	}
	mustClose(t, j)
	if got, want := fileNames(t, dir), []string{"journal-4", "lock", "snapshot-4"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
	if got, want := reopen(t, dir), []Change{set("k", "snapshot2"), set("during", ""), set("after", "")}; !slices.Equal(got, want) {
		t.Errorf("changes after three snapshots = %+v, want %+v", got, want)
	}
}

func TestOpenRecoversFromCrashDuringCompaction(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	mustAppend(t, j, []Change{set("a", "1")})
	mustRotate(t, j)
	mustAppend(t, j, []Change{set("b", "2")})
	before := t.TempDir()
	if err := os.CopyFS(before, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	mustSaveSnapshot(t, j, set("a", "snapshot"))
	mustClose(t, j)

	if got, want := reopen(t, before), []Change{set("a", "1"), set("b", "2")}; !slices.Equal(got, want) {
		t.Errorf("changes after a crash before the snapshot = %+v, want %+v", got, want)
	}

	if err := os.WriteFile(filepath.Join(before, "snapshot-2.tmp"), []byte("part"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := reopen(t, before), []Change{set("a", "1"), set("b", "2")}; !slices.Equal(got, want) {
		t.Errorf("changes after a crash while the snapshot is written = %+v, want %+v", got, want)
	}

	snapshot, err := os.ReadFile(filepath.Join(dir, "snapshot-2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(before, "snapshot-2"), snapshot, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := reopen(t, before), []Change{set("a", "snapshot"), set("b", "2")}; !slices.Equal(got, want) {
		t.Errorf("changes after a crash before old files are removed = %+v, want %+v", got, want)
	}
	if got, want := fileNames(t, before), []string{"journal-2", "lock", "snapshot-2"}; !slices.Equal(got, want) {
		t.Errorf("files after recovery = %q, want %q", got, want)
	}
}

func TestOpenRefusesDirectoryWithMissingOrDamagedFiles(t *testing.T) {
	journalWith := func(change Change) []byte {
		return appendRecord([]byte(fileHeader), change.appendTo(nil))
	}
	complete := journalWith(set("k", "v"))
	tests := []struct {
		name  string
		files map[string][]byte
	}{
		{"first journal is missing", map[string][]byte{"journal-2": complete}},
		{"journal between others is missing", map[string][]byte{"journal-1": complete, "journal-3": complete}},
		{"journal of the snapshot is missing", map[string][]byte{"snapshot-2": complete}},
		{"journal of the snapshot is missing, with a later one", map[string][]byte{"snapshot-2": complete, "journal-3": complete}},
		{"snapshot ends early", map[string][]byte{"snapshot-2": complete[:len(complete)-1], "journal-2": complete}},
		{"earlier journal ends early", map[string][]byte{"journal-1": complete[:len(complete)-1], "journal-2": complete}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, changes, err := openAndRead(dir); err == nil {
				t.Errorf("Open() returned %+v, want an error", changes)
			}
			for name, content := range tt.files {
				after, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || !slices.Equal(after, content) {
					t.Errorf("%s after Open() = %q, %v, want it unchanged", name, after, err)
				}
			}
		})
	}
}

func TestAppendAndSyncDuringCompaction(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	var others sync.WaitGroup
	done := make(chan struct{})
	others.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
				if err := j.Sync(); err != nil {
					t.Errorf("Sync() error = %v", err)
				}
			}
		}
	})
	var state []Change
	for i := range 5 {
		mustRotate(t, j)
		snapshot := slices.Clone(state)
		saved := make(chan error, 1)
		go func() { saved <- j.SaveSnapshot(t.Context(), snapshot) }()
		for k := range 50 {
			change := set(fmt.Sprint(i, "-", k), "")
			mustAppend(t, j, []Change{change})
			state = append(state, change)
		}
		if err := <-saved; err != nil {
			t.Fatalf("SaveSnapshot() error = %v", err)
		}
	}
	close(done)
	others.Wait()
	mustClose(t, j)
	if got, want := reopen(t, dir), state; !slices.Equal(got, want) {
		t.Errorf("changes after changes during snapshots = %+v, want %+v", got, want)
	}
}

func TestCompactionKeepsFilesOfOthers(t *testing.T) {
	dir := t.TempDir()
	names := []string{"journal-x.tmp", "notes.tmp", "snapshot-0", "journal-01", "snapshot-01.tmp"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	j, _ := mustOpen(t, dir)
	mustRotate(t, j)
	mustSaveSnapshot(t, j)
	mustClose(t, j)
	got := fileNames(t, dir)
	for _, name := range names {
		if !slices.Contains(got, name) {
			t.Errorf("files after compaction = %q, want %q too", got, name)
		}
	}
}

func TestSaveSnapshotStopsWithContext(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	mustAppend(t, j, []Change{set("k", "v")})
	mustRotate(t, j)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := j.SaveSnapshot(ctx, []Change{set("k", "v")}); !errors.Is(err, context.Canceled) {
		t.Errorf("SaveSnapshot() error = %v, want context.Canceled", err)
	}
	mustClose(t, j)
	if got, want := reopen(t, dir), []Change{set("k", "v")}; !slices.Equal(got, want) {
		t.Errorf("changes after a canceled snapshot = %+v, want %+v", got, want)
	}
}

// Otherwise, a file that isn't the last one could end early after a power loss.
func TestRotateFailsAfterFailedFlush(t *testing.T) {
	dir := t.TempDir()
	j := &Journal{dir: dir, file: openPipe(t), sequence: 1}
	mustAppend(t, j, []Change{set("k", "v")})
	if err := j.Sync(); err == nil {
		t.Fatal("Sync() of a pipe succeeded, want an error")
	}
	if err := j.Rotate(); err == nil {
		t.Error("Rotate() after a failed flush succeeded, want an error")
	}
	if got := fileNames(t, dir); len(got) != 0 {
		t.Errorf("files = %q, want none", got)
	}
}

func TestNeedsCompaction(t *testing.T) {
	dir := t.TempDir()
	j, _ := mustOpen(t, dir)
	check := func(step string, want bool) {
		t.Helper()
		if got := j.NeedsCompaction(); got != want {
			t.Errorf("NeedsCompaction() after %s = %t, want %t", step, got, want)
		}
	}
	half := []Change{set("k", strings.Repeat("x", minCompactionSize/2))}
	mustAppend(t, j, half)
	check("half of the minimum size", false)
	mustAppend(t, j, half)
	check("the minimum size", true)
	mustClose(t, j)
	j, _ = mustOpen(t, dir)
	check("reopening", true)
	mustRotate(t, j)
	mustSaveSnapshot(t, j, half[0], half[0], half[0])
	check("the snapshot", false)
	mustAppend(t, j, half, half)
	check("less than the size of the snapshot", false)
	mustClose(t, j)
	j, _ = mustOpen(t, dir)
	check("reopening with the snapshot", false)
	mustAppend(t, j, half)
	check("the size of the snapshot", true)
	mustClose(t, j)
}
