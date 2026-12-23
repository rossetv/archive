package web

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/store"
)

func TestActivityShowsARestoreOnlyToThoseWhoMayHearOfTheTrash(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	if err := e.D.Store.MoveToTrash(ctx, claude, e.AlexDoc); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Store.RestoreRecorded(ctx, claude, e.AlexDoc); err != nil {
		t.Fatal(err)
	}

	want := "Took ‘" + alexTitle + "’ out of the Trash"
	rows := e.claudeRows(t, e.Alex)
	i := slices.IndexFunc(rows, func(r claudeChange) bool { return r.What == want })
	if i < 0 || rows[i].Undo != "" || rows[i].Undone || rows[i].Trash {
		t.Fatalf("rows: %s", whats(rows))
	}
	editor := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.AlexCol}}
	if got, err := e.D.claudeChanged(ctx, editor, 0); err != nil || got != nil {
		t.Errorf("someone who may only edit: %+v %v", got, err)
	}
	if rows := e.claudeRows(t, e.Sam); rows != nil {
		t.Errorf("Sam, who sees none of it: %s", whats(rows))
	}
	d, err := e.D.Store.Get(ctx, claude, e.AlexDoc)
	if err != nil || d.History[0].What != "Taken out of the Trash" || d.History[0].CanUndo {
		t.Errorf("history: %+v %v", d.History, err)
	}
}

func TestARestoreByClaudeReadsAsOneInTheConnectorActivity(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	p := authz.Principal{UserID: e.f.Alex, ViaClaude: true, Collections: []int64{e.f.AlexCol}, Perms: authz.View | authz.Trash | authz.Restore}
	if err := store.New(e.f.DB).MoveToTrash(ctx, p, e.f.AlexDoc); err != nil {
		t.Fatal(err)
	}
	if err := store.New(e.f.DB).RestoreRecorded(ctx, p, e.f.AlexDoc); err != nil {
		t.Fatal(err)
	}
	want := "Took " + alexTitle + " out of the Trash"
	if body := e.ok(t, 200, "GET", "/api/connector", ""); !strings.Contains(body, want) {
		t.Errorf("activity: %s", body)
	}
	// Still listed, with the right to the Trash, once the document is back in it.
	if err := store.New(e.f.DB).MoveToTrash(ctx, p, e.f.AlexDoc); err != nil {
		t.Fatal(err)
	}
	if body := e.ok(t, 200, "GET", "/api/connector", ""); !strings.Contains(body, want) {
		t.Errorf("after trashing again: %s", body)
	}
}
