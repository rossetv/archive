package web

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
)

func TestDocsEmptyTrashDeletesOnlyWhatThePageListed(t *testing.T) {
	e := newDocsEnv(t)
	docs := 0
	add := func() {
		docs++
		e.trashDoc(t, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprintf("Old receipt %d", docs), "application/pdf", strings.Repeat(fmt.Sprint(docs), 64)))
	}
	list := func() string {
		return decodeInto[api.TrashResponse](t, e.call(e.Robin, "GET", "/api/trash", nil)).Seen
	}
	empty := func(body string) (int, string) {
		grant := fmt.Sprintf("tok-%d-%s", docs, body)
		rec := e.call(e.Robin, "POST", "/api/trash/empty", strings.NewReader(body), e.stepUp(e.Robin, grant, "empty_trash")...)
		return rec.Code, rec.Body.String()
	}
	refused := func(body string) {
		t.Helper()
		code, out := empty(body)
		if left := e.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`); code != http.StatusConflict || !strings.Contains(out, `"stale":true`) || !strings.Contains(out, "Reload") || left != docs {
			t.Fatalf("got %d %s with %d left of %d", code, out, left, docs)
		}
	}

	add()
	seen := list()
	// A page from before an update says nothing of what it listed, even with nothing new since.
	refused(`{}`)
	add()
	refused(`{"seen":"` + seen + `"}`)
	if code, out := empty(`{"seen":"` + list() + `"}`); code != http.StatusOK {
		t.Fatalf("after listing again: %d %s", code, out)
	}
}

func TestTrashAgreeingAndTakingItBack(t *testing.T) {
	e := newDocsEnv(t)
	e.D.SecLog = seclog.New(e.DB)
	ids := []int64{}
	for i := range 2 {
		ids = append(ids, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprintf("Old leaflet %d", i), "application/pdf", strings.Repeat(fmt.Sprint(i), 64)))
	}
	e.exec(t, `UPDATE documents SET trashed_at = 5, trashed_by = ?, trashed_via_claude = 1`, e.Alex)
	body := fmt.Sprintf(`{"ids":[%d,%d]}`, ids[0], ids[1])
	lines := func() int { return e.count(t, `SELECT COUNT(*) FROM security_log WHERE kind LIKE 'trash_%'`) }

	rec := e.call(e.Robin, "POST", "/api/trash/agree", strings.NewReader(body))
	got := decodeInto[api.TrashAgreeResponse](t, rec)
	if rec.Code != http.StatusOK || !slices.Equal(got.IDs, ids) || got.GoesAt == "" {
		t.Fatalf("agree: %d %s", rec.Code, rec.Body)
	}
	en := e.entryOf(t, seclog.TrashAgreed)
	if en.UserID == nil || *en.UserID != e.Robin || en.Detail["count"] != float64(2) {
		t.Errorf("entry: %+v", en)
	}
	if rec := e.call(e.Robin, "POST", "/api/trash/agree", strings.NewReader(body)); rec.Code != http.StatusOK || lines() != 1 {
		t.Errorf("agreeing again: %d, %d lines", rec.Code, lines())
	}

	rec = e.call(e.Robin, "POST", "/api/trash/ask-again", strings.NewReader(body))
	if back := decodeInto[api.TrashAskAgainResponse](t, rec); rec.Code != http.StatusOK || !slices.Equal(back.IDs, ids) {
		t.Fatalf("ask again: %d %s", rec.Code, rec.Body)
	}
	e.entryOf(t, seclog.TrashAskedAgain)
	if rec := e.call(e.Robin, "POST", "/api/trash/ask-again", strings.NewReader(body)); rec.Code != http.StatusOK || lines() != 2 {
		t.Errorf("asking again twice: %d, %d lines", rec.Code, lines())
	}

	e.exec(t, `UPDATE groups SET perms = ? WHERE name = ?`, int64(authz.View|authz.Restore|authz.EmptyTrash), "Robin group")
	for _, path := range []string{"/api/trash/agree", "/api/trash/ask-again"} {
		if rec := e.call(e.Robin, "POST", path, strings.NewReader(body)); rec.Code != http.StatusForbidden {
			t.Errorf("%s without trash: %d", path, rec.Code)
		}
	}
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = ?`, int64(authz.Trash), "Robin group")
	if rec := e.call(e.Robin, "POST", "/api/trash/agree", strings.NewReader(body)); rec.Code != http.StatusForbidden {
		t.Errorf("without view: %d", rec.Code)
	}
}
