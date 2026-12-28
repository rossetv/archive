package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/store"
)

func TestATitlePutBackAfterClaudeUndidItSurvivesReclassify(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	title := "My own title"
	st := store.New(e.db)
	if _, err := st.Edit(ctx, e.alex, id, api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	var entry int64
	if err := e.db.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = 'title'`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	claude := e.alex
	claude.ViaClaude = true
	_, batch, err := st.UndoAsOne(ctx, claude, entry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, e.alex, batch); err != nil {
		t.Fatal(err)
	}
	e.fake.set("title", "Another title")
	e.fileAgain(t, id)
	if got := e.str(t, `SELECT title FROM documents WHERE id = ?`, id); got != title {
		t.Errorf("title overwritten: %q", got)
	}
}
