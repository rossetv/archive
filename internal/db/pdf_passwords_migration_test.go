package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func pdfPasswordDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (7, 'Household')`,
		`INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
			VALUES (1, 7, 1, 'Payslip', 'ready', 'a.pdf', 'application/pdf', '` + strings.Repeat("a", 64) + `', 'upload', 1, 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestCleanableMarksOnlyTheFileAPaperLeavesBehind(t *testing.T) {
	d := pdfPasswordDB(t)
	marked := func() (got string) {
		t.Helper()
		if err := d.R.QueryRow(`SELECT coalesce(group_concat(sha256), '') FROM cleanable_files`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, q := range []string{`UPDATE documents SET title = 'March'`, `UPDATE documents SET sha256 = sha256, size = 4`} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
		if got := marked(); got != "" {
			t.Fatalf("%s marked %s", q, got)
		}
	}
	if _, err := d.W.Exec(`UPDATE documents SET sha256 = ?`, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	if got := marked(); got != strings.Repeat("a", 64) {
		t.Fatalf("marked %q, want the old file", got)
	}
}

func TestPDFPasswordRemovedLeavesItsPapersKnownByTheirLockedFile(t *testing.T) {
	d := pdfPasswordDB(t)
	for _, q := range []string{
		`INSERT INTO pdf_passwords (id, user_id, ciphertext, last_opened_at) VALUES (3, 1, x'00', 1)`,
		`INSERT INTO unlocked_papers (document_id, locked_sha, password_id, at) VALUES (1, '` + strings.Repeat("c", 64) + `', 3, 1)`,
		`DELETE FROM pdf_passwords WHERE id = 3`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := d.R.QueryRow(`SELECT count(*) FROM unlocked_papers WHERE password_id IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("records left without a password: %d, %v", n, err)
	}
}
