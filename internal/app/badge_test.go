package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
)

func TestTheBadgeCountsOnlyWhatThePersonCanSettle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The processing document has a job that never comes due: without one the
	// start-up pass, running beside this test, takes it for stranded.
	if err := f.app.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
			SELECT 1, ?, s.column1, s.column1, 'f.pdf', 'application/pdf', printf('%064d', s.column2), 'upload', 1, 1
			FROM (VALUES ('needs_look', 1), ('processing', 2)) AS s`, f.alex.UserID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at)
			SELECT id, 'classify', ?, 1, 1 FROM documents WHERE status = 'processing'`, time.Now().Add(24*time.Hour).Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// What start-up does, here after the insert whichever ran first.
	if err := f.app.Pipeline.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	viewer := f.alex
	viewer.Perms = authz.View
	for who, c := range map[string]struct {
		p    authz.Principal
		want int
	}{"an editor": {f.alex, 1}, "a viewer": {viewer, 0}, "someone who cannot see it": {f.sam, 0}} {
		if got, err := f.app.activityCount(ctx, c.p); err != nil || got != c.want {
			t.Errorf("%s: %d %v, want %d", who, got, err, c.want)
		}
	}
}
