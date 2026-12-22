package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	blobRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	snapshotRe = regexp.MustCompile(`^archive-\d{8}\.db$`)
)

// checkNothingLeftBehind refuses a data folder that holds an archive's files or
// snapshots but no archive.db: an empty archive made there would know none of
// the documents.
func checkNothingLeftBehind(data string) error {
	// An empty file holds no more than a missing one.
	st, err := os.Stat(filepath.Join(data, "archive.db"))
	switch {
	case err == nil && st.Size() > 0:
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	documents := 0
	for _, dir := range []string{filepath.Join("files", "files"), "orphans"} {
		err := filepath.WalkDir(filepath.Join(data, dir), func(_ string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil && d.Type().IsRegular() && blobRe.MatchString(d.Name()) {
				documents++
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	var snapshots []string
	for _, dir := range []string{".", "backup"} {
		entries, err := os.ReadDir(filepath.Join(data, dir))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for _, e := range entries {
			if snapshotRe.MatchString(e.Name()) {
				snapshots = append(snapshots, filepath.Join(dir, e.Name()))
			}
		}
	}
	if documents == 0 && len(snapshots) == 0 {
		return nil
	}
	found, todo := []string{}, "Put archive.db back and start again (with a copy from elsewhere, first delete archive.db-wal and archive.db-shm)"
	if documents > 0 {
		found = append(found, fmt.Sprintf("document files (%d)", documents))
	}
	if len(snapshots) > 0 {
		slices.SortFunc(snapshots, func(a, b string) int { return strings.Compare(filepath.Base(b), filepath.Base(a)) })
		found = append(found, "the database snapshot "+snapshots[0])
		from := "/data/" + filepath.ToSlash(snapshots[0])
		todo = "Restore it as docs/backup.md shows, in a container that has the data volume at /data: cp " + from + " /data/archive.db && rm -f /data/archive.db-wal /data/archive.db-shm && chown 65532:65532 /data/archive.db. Then start again"
	}
	return fmt.Errorf("the data folder has no archive.db but holds %s, so no empty archive was made, as it would know none of these documents. %s. To start a new archive instead, first move files, orphans, backup and any snapshot out of the data folder",
		strings.Join(found, " and "), todo)
}
