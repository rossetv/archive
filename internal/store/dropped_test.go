package store

import (
	"context"
	"strings"
	"testing"
)

// remembered is the dropped files and where each leads.
func remembered(t *testing.T, s *Store) string {
	t.Helper()
	return one[string](t, s, `SELECT COALESCE(group_concat(concat_ws(' ', dropped_id, kept_id, substr(sha256, 1, 1), stamp_sha), ', ' ORDER BY dropped_id, sha256), '')
		FROM dropped_scans`)
}

func TestADroppedScansFilesAreRememberedUntilItIsBack(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]func(t *testing.T, s *Store){
		"undone": func(t *testing.T, s *Store) { undoKept(t, s, "new") },
		"put back by hand": func(t *testing.T, s *Store) {
			if err := s.Restore(context.Background(), answerer, oldScan); err != nil {
				t.Fatal(err)
			}
		},
	} {
		s := copyStore(t)
		exec(t, s, "UPDATE documents SET stamp_sha = '1:abc' WHERE id = 1")
		run(t, s, "INSERT INTO unlocked_papers (document_id, locked_sha, at) VALUES (1, ?, 1)", strings.Repeat("c", 64))
		answerCopy(t, s, 7, "new")
		if got := remembered(t, s); got != "1 30 a 1:abc, 1 30 c" {
			t.Errorf("%s: remembered %q", name, got)
		}
		back(t, s)
		if got := remembered(t, s); got != "" {
			t.Errorf("%s: still remembered %q", name, got)
		}
	}
}

func TestAFileThatGivesNoStampIsRememberedWithoutOne(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET stamp_sha = '1:' WHERE id = 30")
	answerCopy(t, s, 7, "old")
	if got := one[int](t, s, "SELECT COUNT(*) FROM dropped_scans WHERE dropped_id = 30 AND kept_id = 1 AND stamp_sha IS NULL"); got != 1 {
		t.Errorf("remembered %q", remembered(t, s))
	}
}

func TestWhatLeadsToADeletedScanGoesOnToItsKeptOneOrIsForgotten(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	thirdScan(t, s, 1)
	exec(t, s, "INSERT INTO dropped_scans VALUES (1, 30, 'a', NULL), (30, 31, 'b', NULL)")
	exec(t, s, "DELETE FROM documents WHERE id = 30")
	if got := remembered(t, s); got != "-1 31 b, 1 31 a" {
		t.Errorf("after the middle one went: %q", got)
	}
	exec(t, s, "DELETE FROM documents WHERE id = 31")
	if got := remembered(t, s); got != "" {
		t.Errorf("after the kept one went: %q", got)
	}
}
