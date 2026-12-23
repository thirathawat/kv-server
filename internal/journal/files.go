package journal

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	journalPrefix   = "journal-"
	snapshotPrefix  = "snapshot-"
	temporarySuffix = ".tmp"
)

func journalName(sequence int) string {
	return journalPrefix + strconv.Itoa(sequence)
}

func snapshotName(sequence int) string {
	return snapshotPrefix + strconv.Itoa(sequence)
}

// foundFiles describes the files of a journal.
type foundFiles struct {
	// snapshot is the number of the last snapshot, or 0 without one.
	snapshot int
	// journals are the numbers of the journal files with later changes, in order.
	journals []int
	// obsolete are the names of files that a crash left or a snapshot replaced.
	obsolete []string
}

// findFiles returns the files in dir that hold the changes. It fails if one of them
// is missing.
func findFiles(dir string) (foundFiles, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return foundFiles{}, err
	}
	var found foundFiles
	var journals, snapshots []int
	for _, entry := range entries {
		name := entry.Name()
		if sequence, ok := parseName(name, journalPrefix); ok {
			journals = append(journals, sequence)
		} else if sequence, ok := parseName(name, snapshotPrefix); ok {
			snapshots = append(snapshots, sequence)
		} else if isTemporary(name) {
			found.obsolete = append(found.obsolete, name)
		}
	}
	slices.Sort(journals)
	slices.Sort(snapshots)
	if len(snapshots) > 0 {
		found.snapshot = snapshots[len(snapshots)-1]
	}
	for _, sequence := range snapshots {
		if sequence < found.snapshot {
			found.obsolete = append(found.obsolete, snapshotName(sequence))
		}
	}
	next := max(found.snapshot, 1)
	for _, sequence := range journals {
		if sequence < found.snapshot {
			found.obsolete = append(found.obsolete, journalName(sequence))
			continue
		}
		if sequence != next {
			return foundFiles{}, missingFile(dir, next)
		}
		found.journals = append(found.journals, sequence)
		next++
	}
	if found.snapshot != 0 && len(found.journals) == 0 {
		return foundFiles{}, missingFile(dir, next)
	}
	return found, nil
}

// parseName returns the number in a file name that starts with prefix.
func parseName(name, prefix string) (sequence int, ok bool) {
	digits, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false
	}
	sequence, err := strconv.Atoi(digits)
	return sequence, err == nil && sequence > 0 && strconv.Itoa(sequence) == digits
}

// isTemporary reports whether name is that of an incomplete file from createFile.
func isTemporary(name string) bool {
	name, ok := strings.CutSuffix(name, temporarySuffix)
	_, isJournal := parseName(name, journalPrefix)
	_, isSnapshot := parseName(name, snapshotPrefix)
	return ok && (isJournal || isSnapshot)
}

func missingFile(dir string, sequence int) error {
	return fmt.Errorf("%s is missing", filepath.Join(dir, journalName(sequence)))
}

// createFile creates a file with the file header and what write adds. The file
// appears at path only when it's complete and survives a power loss.
func createFile(path string, write func(*bufio.Writer) error) error {
	file, err := os.OpenFile(path+temporarySuffix, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(file, 1<<20)
	_, err = w.WriteString(fileHeader)
	if err == nil {
		err = write(w)
	}
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(path+temporarySuffix, path); err != nil {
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

func truncateFile(path string, size int64) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return errors.Join(file.Truncate(size), file.Sync(), file.Close())
}

func removeFiles(dir string, names []string) error {
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
