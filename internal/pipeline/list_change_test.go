package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func (e *env) senderOf(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT coalesce((SELECT name FROM senders WHERE id = d.sender_id), '') FROM documents d WHERE d.id = ?`, id)
}

func (e *env) fileAgain(t *testing.T, id int64) {
	t.Helper()
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
}

func TestFileAgainFillsASenderTakenOffTheList(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	admin := authz.Principal{UserID: e.alex.UserID, Perms: authz.ManageSettings | e.alex.Perms, AllCollections: true}
	lists := &taxonomy.Service{DB: e.db}
	first := e.upload(t, "bill.pdf", pdfOf(billText))
	second := e.upload(t, "other.pdf", pdfOf(billText+" Second copy."))
	e.status(t, first, "ready")
	e.status(t, second, "ready")
	e.jobsIdle(t)

	var acme int64
	if err := e.db.R.QueryRow(`SELECT id FROM senders WHERE name = 'Acme Energy'`).Scan(&acme); err != nil {
		t.Fatal(err)
	}
	if err := lists.Delete(ctx, admin, taxonomy.Sender, acme); err != nil {
		t.Fatal(err)
	}
	// The first puts the name back, which may take the old id again.
	e.fileAgain(t, first)
	e.fileAgain(t, second)
	for _, id := range []int64{first, second} {
		if got := e.senderOf(t, id); got != "Acme Energy" {
			t.Errorf("document %d: sender %q", id, got)
		}
	}
}

func TestFileAgainFillsASenderRemovedBeforeListChangesWereMarked(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	for _, q := range []string{
		`UPDATE documents SET sender_id = NULL`,
		`DELETE FROM senders`,
		`INSERT INTO history (document_id, at, user_id, field, old) SELECT id, 1, owner_id, 'sender', '{"id":99,"name":"Gone Ltd"}' FROM documents`,
	} {
		if _, err := e.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.fileAgain(t, id)
	if got := e.senderOf(t, id); got != "Acme Energy" {
		t.Errorf("sender %q", got)
	}
}

func TestFileAgainKeepsASenderAPersonSet(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	name := "Sam's Garage"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Sender: &api.SetRef{Name: name}}); err != nil {
		t.Fatal(err)
	}
	// The history alone must hold it, should the mark be missing.
	if _, err := e.db.W.Exec(`UPDATE documents SET set_by_person = 0`); err != nil {
		t.Fatal(err)
	}
	e.fileAgain(t, id)
	if got := e.senderOf(t, id); got != name {
		t.Errorf("sender %q", got)
	}
}
