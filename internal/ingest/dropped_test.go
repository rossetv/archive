package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

func take(t *testing.T, s *Service, p authz.Principal, b []byte) Result {
	t.Helper()
	res, err := s.Ingest(context.Background(), p, up("scan.pdf", b))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// drop is what keeping another scan leaves behind.
func drop(t *testing.T, d *db.DB, dropped, kept int64) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO dropped_scans SELECT id, ?2, sha256, stamp_sha FROM documents WHERE id = ?1`,
		`UPDATE documents SET trashed_at = 1 WHERE id = ?1`,
	} {
		if _, err := d.W.Exec(q, dropped, kept); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAddingADroppedFileLeadsToTheScanThatWasKept(t *testing.T) {
	s, d := setup(t)
	p := principal(1, 1)
	first, second, third := take(t, s, p, pdf("a")), take(t, s, p, pdf("b")), take(t, s, p, pdf("c"))
	drop(t, d, first.DocumentID, second.DocumentID)
	drop(t, d, second.DocumentID, third.DocumentID)
	want := Result{DocumentID: third.DocumentID, Duplicate: true}
	if got := take(t, s, p, pdf("a")); got != want {
		t.Errorf("through two drops: %+v", got)
	}
	if _, err := d.W.Exec(`DELETE FROM documents WHERE id IN (?, ?)`, first.DocumentID, second.DocumentID); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"a", "b"} {
		if got := take(t, s, p, pdf(file)); got != want {
			t.Errorf("%s after the Trash was emptied: %+v", file, got)
		}
	}
}

func TestADroppedFileIsRecognisedByItsStampAndByItsLockedFile(t *testing.T) {
	s, d := setup(t)
	p := principal(1, 1)
	gone, kept := take(t, s, p, download(1, "Due 1 March")), take(t, s, p, pdf("b"))
	drop(t, d, gone.DocumentID, kept.DocumentID)
	locked := sha256.Sum256(pdf("locked"))
	if _, err := d.W.Exec(`INSERT INTO dropped_scans VALUES (?, ?, ?, NULL)`, gone.DocumentID, kept.DocumentID, hex.EncodeToString(locked[:])); err != nil {
		t.Fatal(err)
	}
	// As once the Trash is emptied.
	if _, err := d.W.Exec(`DELETE FROM documents WHERE id = ?`, gone.DocumentID); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string][]byte{"locked file": pdf("locked"), "stamp": download(2, "Due 1 March")} {
		if got := take(t, s, p, file); !got.Duplicate || got.DocumentID != kept.DocumentID {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestADroppedFileIsTakenInWhereTheKeptScanIsNotThereForTheUploader(t *testing.T) {
	for name, q := range map[string]string{
		"in the Trash": `UPDATE documents SET trashed_at = 1 WHERE id = ?`,
		"deleted":      `DELETE FROM documents WHERE id = ?`,
		"out of sight": `UPDATE documents SET collection_id = 2, owner_id = 2 WHERE id = ?`,
	} {
		s, d := setup(t)
		p := principal(1, 1)
		gone, kept := take(t, s, p, pdf("a")), take(t, s, p, pdf("b"))
		drop(t, d, gone.DocumentID, kept.DocumentID)
		if _, err := d.W.Exec(q, kept.DocumentID); err != nil {
			t.Fatal(err)
		}
		if got := take(t, s, p, pdf("a")); got.Duplicate {
			t.Errorf("%s: refused, %+v", name, got)
		}
	}
}
