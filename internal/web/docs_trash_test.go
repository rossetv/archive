package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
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
