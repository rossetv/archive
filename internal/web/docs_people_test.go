package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

// named is the people Alex's document names, as the page is told them.
func (e *docsEnv) named(t *testing.T) string {
	t.Helper()
	var names []string
	for _, p := range decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, ""), nil)).People {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

func (e *docsEnv) send(user int64, method, path, body string) (int, string) {
	rec := e.call(user, method, path, strings.NewReader(body), "Content-Type", "application/json")
	return rec.Code, rec.Body.String()
}

func TestAnEditorAddsAndRemovesPeople(t *testing.T) {
	e := newDocsEnv(t)
	if code, body := e.send(e.Robin, "GET", docPath(e.AlexDoc, ""), ""); code != 200 || !strings.Contains(body, `"people":[]`) {
		t.Fatalf("a document naming nobody: %d %s", code, body)
	}
	code, body := e.send(e.Robin, "PATCH", docPath(e.AlexDoc, ""), `{"add_people":[{"name":"Sam Example"},{"name":"Alex Example"}]}`)
	if got := e.named(t); code != 200 || got != "Alex Example, Sam Example" {
		t.Fatalf("add: %d %q %s", code, got, body)
	}
	code, body = e.send(e.Robin, "POST", "/api/bulk", `{"ids":[`+itoa(e.AlexDoc)+`],"op":"remove_people","value":{"name":"Sam Example"}}`)
	if got := e.named(t); code != 200 || got != "Alex Example" {
		t.Fatalf("bulk remove: %d %q %s", code, got, body)
	}
}

func TestOnePersonIsNeverReadAsTheWholeSet(t *testing.T) {
	e := newDocsEnv(t)
	e.send(e.Alex, "PATCH", docPath(e.AlexDoc, ""), `{"add_people":[{"name":"Alex Example"},{"name":"Sam Example"}]}`)
	id := itoa(e.AlexDoc)
	for _, c := range []struct{ method, path, body, says string }{
		{"PATCH", docPath(e.AlexDoc, ""), `{"person":{"name":"Robin Example"}}`, "person is no longer accepted"},
		{"PATCH", docPath(e.AlexDoc, ""), `{"title":"x","person":{}}`, "person is no longer accepted"},
		{"PATCH", docPath(e.AlexDoc, ""), `{"people":[],"seen":{"person":"Alex Example"}}`, "person is no longer accepted"},
		{"POST", "/api/bulk", `{"ids":[` + id + `],"op":"set_person","value":{}}`, "set_person is no longer accepted"},
		{"POST", "/api/bulk", `{"ids":[` + id + `],"op":"add_people","person":{"name":"Robin Example"}}`, "person is no longer accepted"},
	} {
		if code, body := e.send(e.Alex, c.method, c.path, c.body); code != http.StatusBadRequest || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
	}
	if got := e.named(t); got != "Alex Example, Sam Example" {
		t.Errorf("it names %q", got)
	}
}

func TestPeopleAreKeptFromThoseWhoMayNotChangeOrSeeThem(t *testing.T) {
	e := newDocsEnv(t)
	e.send(e.Alex, "PATCH", docPath(e.AlexDoc, ""), `{"add_people":[{"name":"Alex Example"}]}`)
	viewer := e.viewer(t)
	id := itoa(e.AlexDoc)
	for _, c := range []struct {
		user         int64
		method, path string
		body         string
		want         int
	}{
		{viewer, "PATCH", docPath(e.AlexDoc, ""), `{"add_people":[{"name":"Sam Example"}]}`, 403},
		{viewer, "PATCH", docPath(e.AlexDoc, ""), `{"people":[]}`, 403},
		{viewer, "POST", "/api/bulk", `{"ids":[` + id + `],"op":"add_people","value":{"name":"Sam Example"}}`, 403},
		{e.Sam, "PATCH", docPath(e.AlexDoc, ""), `{"people":[],"seen":{"people":[]}}`, 404},
		{e.Sam, "GET", docPath(e.AlexDoc, "/review"), "", 404},
	} {
		if code, body := e.send(c.user, c.method, c.path, c.body); code != c.want || strings.Contains(body, "Alex Example") {
			t.Errorf("%d %s %s: %d %s", c.user, c.method, c.body, code, body)
		}
	}
	if got := e.named(t); got != "Alex Example" {
		t.Errorf("it names %q", got)
	}
}

func TestTheWholeSetOfPeopleIsRefusedWithoutThoseShown(t *testing.T) {
	e := newDocsEnv(t)
	path := docPath(e.AlexDoc, "")
	e.send(e.Alex, "PATCH", path, `{"add_people":[{"name":"Alex Example"}]}`)
	for _, body := range []string{
		`{"people":[]}`,
		`{"title":"x","people":[{"name":"Kim Example"}],"seen":{"title":null}}`,
		`{"people":[],"seen":{"people":null}}`,
	} {
		if code, got := e.send(e.Alex, "PATCH", path, body); code != http.StatusBadRequest || !strings.Contains(got, "send seen.people with people") {
			t.Errorf("%s: %d %s", body, code, got)
		}
	}
	// Saying nobody was shown is a statement, and no longer true of this one.
	if code, got := e.send(e.Alex, "PATCH", path, `{"people":[],"seen":{"people":[]}}`); code != http.StatusConflict {
		t.Errorf("shown nobody: %d %s", code, got)
	}
	if got := e.named(t); got != "Alex Example" {
		t.Errorf("it names %q", got)
	}
}

// viewer is a user who sees Alex's collection and may change nothing in it.
func (e *docsEnv) viewer(t *testing.T) int64 {
	t.Helper()
	ctx := context.Background()
	id, err := e.Auth.CreateUser(ctx, "kim@example.com", "Kim")
	if err != nil {
		t.Fatal(err)
	}
	gid, err := e.Auth.CreateGroup(ctx, auth.Group{Name: "Kim group", Collections: []int64{e.AlexCol}, Perms: authz.View})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Auth.SetUserGroups(ctx, id, []int64{gid}); err != nil {
		t.Fatal(err)
	}
	tok, err := e.Auth.CreateSession(ctx, id, auth.KindNormal, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	e.viewerID, e.viewerC = id, &http.Cookie{Name: SessionCookie, Value: tok}
	return id
}
