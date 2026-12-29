package pipeline

import (
	"context"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz/system"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestAnAnswerAboutTheOrderOfADateFollowsTheSender(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t, 2)
	e.fake.set("confidence", "low")
	e.fake.set("reason", "The date reads two ways")
	e.fake.set("date", "2022-04-02")
	e.fake.set("doubts", []any{anID{"field": "date", "why": "The date reads two ways", "printed": "04/02/2022",
		"others": []any{map[string]any{"value": "2022-02-04", "printed": "04/02/2022"}}}})
	papers := 0
	arrives := func(sender, want string) int64 {
		t.Helper()
		e.fake.set("sender", sender)
		papers++
		id := e.file(t, fmt.Sprintf("Received 04/02/2022 by post, no. %d", papers))
		if got := e.str(t, `SELECT status || ' ' || doc_date FROM documents WHERE id = ?`, id); got != want {
			t.Fatalf("a paper from %s is %q, want %q", sender, got, want)
		}
		return id
	}
	const asked, filed = "needs_look 2022-04-02", "ready 2022-02-04"

	first := arrives("Acme Energy", asked)
	date := "2022-02-04"
	if _, err := store.New(e.db).Edit(ctx, e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	arrives("Acme Energy", filed)
	arrives("Acme Water", asked)

	senders := &taxonomy.Service{DB: e.db}
	id := func(name string) (id int64) {
		t.Helper()
		if err := e.db.R.QueryRow(`SELECT id FROM senders WHERE name = ?`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	undo := func() {
		t.Helper()
		if _, err := senders.Undo(ctx, system.Principal(), e.str(t, `SELECT batch FROM value_changes WHERE action <> 'undo' ORDER BY id DESC LIMIT 1`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := senders.Merge(ctx, system.Principal(), taxonomy.Sender, id("Acme Energy"), id("Acme Water")); err != nil {
		t.Fatal(err)
	}
	arrives("Acme Water", filed)
	undo()
	arrives("Acme Water", asked)
	arrives("Acme Energy", filed)
	if err := senders.Delete(ctx, system.Principal(), taxonomy.Sender, id("Acme Energy")); err != nil {
		t.Fatal(err)
	}
	arrives("Acme Energy", asked)
	undo()
	arrives("Acme Energy", filed)
}
