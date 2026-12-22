package app

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/authz"
)

func TestTheBadgeCountsOnlyWhatThePersonCanSettle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
		SELECT 1, ?, s.column1, s.column1, 'f.pdf', 'application/pdf', printf('%064d', s.column2), 'upload', 1, 1
		FROM (VALUES ('needs_look', 1), ('processing', 2)) AS s`, f.alex.UserID); err != nil {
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
