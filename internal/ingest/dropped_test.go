package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/stamps"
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
	want := Result{DocumentID: third.DocumentID, Duplicate: true, Dropped: true}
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

// SQLite gives the id of a deleted paper to the next one.
func TestAPaperThatTakesADroppedScansIdIsNotLedElsewhere(t *testing.T) {
	for name, gone := range map[string][]string{"once": {"a"}, "twice": {"a", "b"}} {
		s, d := setup(t)
		p := principal(1, 1)
		bill := take(t, s, p, pdf("gas bill"))
		var last int64
		for _, file := range gone {
			last = take(t, s, p, pdf(file)).DocumentID
			drop(t, d, last, bill.DocumentID)
			exec(t, d, `DELETE FROM documents WHERE id = ?`, last)
		}
		passport := take(t, s, p, pdf("passport"))
		if passport.DocumentID != last {
			t.Fatalf("%s: the id was not given again: %d, %d", name, passport.DocumentID, last)
		}
		drop(t, d, take(t, s, p, pdf("worse scan")).DocumentID, passport.DocumentID)
		if got := take(t, s, p, pdf("worse scan")); got.DocumentID != passport.DocumentID {
			t.Errorf("%s: the worse scan leads to %+v, want %d", name, got, passport.DocumentID)
		}
		exec(t, d, `DELETE FROM documents WHERE id = ?`, passport.DocumentID)
		if got := take(t, s, p, pdf("worse scan")); got.Duplicate {
			t.Errorf("%s: refused once the passport is gone, %+v", name, got)
		}
		for _, file := range gone {
			if got := take(t, s, p, pdf(file)); got.DocumentID != bill.DocumentID {
				t.Errorf("%s: %s leads to %+v, want %d", name, file, got, bill.DocumentID)
			}
		}
	}
}

func TestFillStampsRenewsTheHashOfADroppedScanWithItsPapers(t *testing.T) {
	// The Trash may be emptied while other files are hashed.
	for name, meanwhile := range map[string]string{"in the Trash": `SELECT 1`, "deleted meanwhile": `DELETE FROM documents WHERE trashed_at = 1`} {
		s, d := setup(t)
		p := principal(1, 1)
		take(t, s, p, download(1, "Due 2 March"))
		gone, kept := take(t, s, p, download(1, "Due 1 March")), take(t, s, p, pdf("b"))
		exec(t, d, `UPDATE documents SET stamp_sha = '1:abc' WHERE id <> ?`, kept.DocumentID)
		drop(t, d, gone.DocumentID, kept.DocumentID)
		exec(t, d, `CREATE TRIGGER meanwhile AFTER UPDATE OF stamp_sha ON documents WHEN new.trashed_at IS NULL BEGIN `+meanwhile+`; END`)
		s.FillStamps(context.Background())
		if got := take(t, s, p, download(2, "Due 1 March")); got.DocumentID != kept.DocumentID {
			t.Errorf("%s: a second download leads to %+v, want %d", name, got, kept.DocumentID)
		}
	}
}

func TestFillStampsGivesAPaperWithTheIdOfADeletedOneNoHashOfIts(t *testing.T) {
	s, d := setup(t)
	p := principal(1, 1)
	take(t, s, p, download(1, "Due 1 March"))
	gone := take(t, s, p, download(1, "Due 2 March")).DocumentID
	exec(t, d, `UPDATE documents SET stamp_sha = '1:abc'`)
	// While the first is hashed the second is deleted and its id goes to another paper.
	exec(t, d, fmt.Sprintf(`CREATE TRIGGER meanwhile AFTER UPDATE OF stamp_sha ON documents WHEN new.id <> %[1]d BEGIN
		UPDATE documents SET sha256 = '%064[1]d', stamp_sha = '%[2]s' WHERE id = %[1]d; END`, gone, stamps.None))
	s.FillStamps(context.Background())
	if got := take(t, s, p, download(2, "Due 2 March")); got.Duplicate {
		t.Errorf("the deleted file leads to an unrelated paper: %+v", got)
	}
}

func TestFillStampsRenewsNeitherHashWithoutTheOther(t *testing.T) {
	s, d := setup(t)
	p := principal(1, 1)
	gone, kept := take(t, s, p, download(1, "Due 1 March")), take(t, s, p, pdf("b"))
	drop(t, d, gone.DocumentID, kept.DocumentID)
	exec(t, d, `UPDATE documents SET stamp_sha = '1:abc' WHERE id = ?`, gone.DocumentID)
	exec(t, d, `CREATE TRIGGER stop BEFORE UPDATE ON dropped_scans BEGIN SELECT RAISE(ABORT, 'no'); END`)
	s.FillStamps(context.Background())
	if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha = '1:abc'`); n != 1 {
		t.Error("the paper's hash was renewed alone")
	}
}
