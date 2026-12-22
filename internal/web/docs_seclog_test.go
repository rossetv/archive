package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/seclog"
)

// entryOf returns the only security log entry of kind, failing if there is not exactly one.
func (e *docsEnv) entryOf(t *testing.T, kind string) seclog.Entry {
	t.Helper()
	all, _, err := seclog.New(e.DB).List(context.Background(), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var got []seclog.Entry
	for _, en := range all {
		if en.Kind == kind {
			got = append(got, en)
		}
	}
	if len(got) != 1 {
		t.Fatalf("%d %q entries in the security log, want 1: %+v", len(got), kind, all)
	}
	return got[0]
}

func TestEmptyingTheTrashIsLoggedWithTheCountAndWhoDidIt(t *testing.T) {
	e := newDocsEnv(t)
	e.D.SecLog = seclog.New(e.DB)
	for i, sha := range []string{"1", "2"} {
		e.trashDoc(t, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprintf("Trashed %d", i), "application/pdf", strings.Repeat(sha, 64)))
	}
	seen := decodeInto[api.TrashResponse](t, e.call(e.Robin, "GET", "/api/trash", nil, TrashSeenHeader, "1")).Seen
	body := strings.NewReader(`{"seen":"` + seen + `"}`)
	if rec := e.call(e.Robin, "POST", "/api/trash/empty", body, e.stepUp(e.Robin, "tok", "empty_trash")...); rec.Code != 200 {
		t.Fatalf("empty: %d", rec.Code)
	}
	en := e.entryOf(t, seclog.TrashEmptied)
	if en.UserID == nil || *en.UserID != e.Robin || en.Detail["count"] != float64(2) {
		t.Errorf("entry: %+v", en)
	}
}

func TestHeldMailDecisionsAreLoggedWithWhoMadeThem(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	e.D.SecLog = seclog.New(e.DB)
	if rec := e.json(e.Alex, "POST", "/api/held/7/accept", api.AcceptHeldRequest{UserID: e.Sam}); rec.Code != 200 {
		t.Fatalf("accept: %d", rec.Code)
	}
	if rec := e.call(e.Alex, "POST", "/api/held/8/drop", nil); rec.Code != 200 {
		t.Fatalf("drop: %d", rec.Code)
	}
	acc, drop := e.entryOf(t, seclog.HeldAccepted), e.entryOf(t, seclog.HeldDropped)
	if acc.UserID == nil || *acc.UserID != e.Alex || acc.Detail["held"] != float64(7) || acc.Detail["for_user"] != float64(e.Sam) {
		t.Errorf("accepted: %+v", acc)
	}
	if drop.UserID == nil || *drop.UserID != e.Alex || drop.Detail["held"] != float64(8) {
		t.Errorf("dropped: %+v", drop)
	}
}

func TestDeletingForeverIsLoggedWithTheDocumentAndWhoDidIt(t *testing.T) {
	e := newDocsEnv(t)
	e.D.SecLog = seclog.New(e.DB)
	id := e.addDoc(t, e.Alex, e.AlexCol, "Trashed", "application/pdf", strings.Repeat("d", 64))
	e.trashDoc(t, id)
	hdr := e.stepUp(e.Robin, "tok", fmt.Sprintf("delete_forever:%d", id))
	if rec := e.call(e.Robin, "DELETE", docPath(id, ""), nil, hdr...); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
	en := e.entryOf(t, seclog.DeletedForever)
	if en.UserID == nil || *en.UserID != e.Robin || en.Detail["document"] != float64(id) {
		t.Errorf("entry: %+v", en)
	}
}
