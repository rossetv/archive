package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/store"
)

func TestRetryFilesAPaperThatOnlySomeoneSinceDeletedWroteOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	ctx := context.Background()
	e.noKey.Store(true)
	id := e.upload(t, "scan0001.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	e.exec(t, `INSERT INTO groups (id, name, perms) VALUES (101, 'Admins', ?)`, int64(auth.EveryPerm))
	e.exec(t, `INSERT INTO group_members (group_id, user_id) VALUES (101, ?)`, e.alex.UserID)
	users := &auth.Service{DB: e.db}
	noa, err := users.CreateUser(ctx, "noa@example.com", "Noa")
	if err != nil {
		t.Fatal(err)
	}
	p := e.alex
	p.UserID = noa
	note := "Paid in cash"
	if _, err := store.New(e.db).Edit(ctx, p, id, api.PatchRequest{Note: &note}); err != nil {
		t.Fatal(err)
	}
	if err := users.DeleteUser(ctx, noa); err != nil {
		t.Fatal(err)
	}

	e.noKey.Store(false)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT title || '|' || COALESCE(doc_date, '') || '|' || note FROM documents WHERE id = ?`, id); got != "Electricity bill|2024-03-01|Paid in cash" {
		t.Errorf("filed as %s", got)
	}
}
