package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestScopedAdminRenamingOntoANameUsedOnlyOnHiddenDocumentsIsToldTheNameCannotBeUsed(t *testing.T) {
	e := newSettingsEnv(t)
	ins := func(doc string, name string) int64 {
		res, err := e.f.DB.W.Exec(`INSERT INTO senders (name) VALUES (?)`, name)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := e.f.DB.W.Exec(`UPDATE documents SET sender_id = ? WHERE id = ?`, id, doc); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine := ins(fmt.Sprint(e.f.AlexDoc), "Acme Energy")
	ins(fmt.Sprint(e.f.SamDoc), "Hidden Supplier")
	rec := e.do(e.f.Alex, "POST", fmt.Sprintf("/api/taxonomy/sender/%d/rename", mine), `{"name":"Hidden Supplier"}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "that name can't be used") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestTheImpactOfAChangeCountsTheDocumentsInTheTrashToo(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	res, err := e.f.DB.W.Exec(`INSERT INTO tags (name) VALUES ('Energy')`)
	if err != nil {
		t.Fatal(err)
	}
	tag, _ := res.LastInsertId()
	if _, err := e.f.DB.W.Exec(`INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?), (?, ?)`, e.f.AlexDoc, tag, e.f.SamDoc, tag); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, e.f.SamDoc); err != nil {
		t.Fatal(err)
	}
	var got api.ImpactResponse
	authDecodeInto(t, e.do(e.f.Alex, "GET", fmt.Sprintf("/api/taxonomy/tag/%d/impact", tag), ""), &got)
	if got.Documents != 1 || got.InTrash != 1 {
		t.Errorf("documents %d, in the Trash %d, want 1 and 1", got.Documents, got.InTrash)
	}
}
