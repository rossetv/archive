package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "That name can't be used here.") {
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

func TestRenamingOntoANameWithTheOtherApostropheAsksForAMerge(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO senders (id, name) VALUES (90, 'O’Brien'), (91, 'Obrien')`); err != nil {
		t.Fatal(err)
	}
	rec := e.do(e.f.Alex, "POST", "/api/taxonomy/sender/91/rename", `{"name":"O'Brien"}`)
	if rec.Code != 409 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestDocsFinderTakesEitherApostrophe(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE collections SET name = 'Alex’s papers' WHERE id = ?`, e.AlexCol)
	rec := e.json(e.Alex, "GET", "/api/values/collection?q=alex%27s", nil)
	if res := decodeInto[api.ValuesResponse](t, rec); len(res.Values) != 1 {
		t.Errorf("finder: %d %s", rec.Code, rec.Body)
	}
}

func TestACollectionWithOnlyTrashedDocumentsSaysSoAndWhatToDo(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	if _, err := e.f.DB.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, e.f.AlexDoc); err != nil {
		t.Fatal(err)
	}
	var got api.CollectionsResponse
	authDecodeInto(t, e.do(e.f.Alex, "GET", "/api/collections", ""), &got)
	for _, c := range got.Collections {
		if c.ID == e.f.AlexCol && (c.Documents != 0 || c.InTrash != 1) {
			t.Errorf("documents %d, in the Trash %d, want 0 and 1", c.Documents, c.InTrash)
		}
	}
	rec := e.do(e.f.Alex, "PUT", "/api/collections", fmt.Sprintf(`{"version":"%s","collections":[{"id":%d,"name":"Sam household"}],"default_id":%d}`, got.Version, e.f.SamCol, e.f.SamCol))
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `1 document in Trash; put it back and move it"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestACollectionsTrashRefusalOffersOnlyWhatTheCallerCanDo(t *testing.T) {
	const has, others = "Alex household still has ", "someone who can put "
	for _, c := range []struct {
		name string
		lack authz.Perm
		add  authz.Perm
		want string
	}{
		{"no Trash rights", authz.Trash | authz.Restore | authz.EmptyTrash, 0, has + "documents in Trash; " + others + "them back and move them, or empty the Trash, has to do it"},
		{"may only move to Trash", authz.Restore | authz.EmptyTrash, 0, has + "1 document in Trash; " + others + "it back and move it, or empty the Trash, has to do it"},
		{"may put back but not move", authz.Edit | authz.EmptyTrash, 0, has + "1 document in Trash; " + others + "it back and move it, or empty the Trash, has to do it"},
		{"may put back and move", authz.EmptyTrash, 0, has + `1 document in Trash; put it back and move it"`},
		{"may do either", 0, authz.EmptyTrash, has + `1 document in Trash; put it back and move it, or empty the Trash"`},
		{"may only empty", authz.Restore, authz.EmptyTrash, has + `1 document in Trash; empty the Trash"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newSettingsEnv(t)
			e.seeAll(t)
			if _, err := e.f.DB.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, e.f.AlexDoc); err != nil {
				t.Fatal(err)
			}
			if _, err := e.f.DB.W.Exec(`UPDATE groups SET perms = perms & ~? | ? WHERE name = 'Alex group'`, c.lack, c.add); err != nil {
				t.Fatal(err)
			}
			var got api.CollectionsResponse
			authDecodeInto(t, e.do(e.f.Alex, "GET", "/api/collections", ""), &got)
			rec := e.do(e.f.Alex, "PUT", "/api/collections", fmt.Sprintf(`{"version":"%s","collections":[{"id":%d,"name":"Sam household"}],"default_id":%d}`, got.Version, e.f.SamCol, e.f.SamCol))
			if rec.Code != 409 || !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestChangingSeveralValuesAtOnce(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO tags (id, name) VALUES (90, 'Energy'), (91, 'Power'), (92, 'Utilities'), (93, 'Old')`); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{"impact": `{"ids":[90]}`, "delete": `{"ids":[90]}`, "merge": `{"ids":[90],"into_id":92}`} {
		if rec := e.do(e.f.Alex, "POST", "/api/taxonomy/tag/"+path, body); rec.Code != 409 || !strings.Contains(rec.Body.String(), "every collection") {
			t.Errorf("%s by someone who does not see everything: %d %s", path, rec.Code, rec.Body)
		}
	}
	e.seeAll(t)
	e.ok(t, 400, "POST", "/api/taxonomy/tag/delete", `{"ids":[]}`)
	e.ok(t, 400, "POST", "/api/taxonomy/tag/merge", `{"ids":[90,92],"into_id":92}`)
	if out := e.ok(t, 409, "POST", "/api/taxonomy/tag/delete", `{"ids":[90,999]}`); !strings.Contains(out, "nothing was changed") {
		t.Error(out)
	}
	if out := e.ok(t, 200, "POST", "/api/taxonomy/tag/merge", `{"ids":[91,90,90],"into_id":92}`); !strings.Contains(out, `"name":"Utilities"`) {
		t.Error(out)
	}
	e.ok(t, 204, "POST", "/api/taxonomy/tag/delete", `{"ids":[92,93]}`)
	var logged int
	if err := e.f.DB.R.QueryRow(`SELECT COUNT(*) FROM security_log WHERE detail LIKE '%"setting":"taxonomy"%'`).Scan(&logged); err != nil || logged != 4 {
		t.Errorf("%d security log lines, want one for each value (%v)", logged, err)
	}
}
