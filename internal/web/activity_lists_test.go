package web

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// said is what each change by Claude says, newest first.
func (e *docsEnv) said(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, r := range e.claudeRows(t, e.Alex) {
		out = append(out, r.What)
	}
	return out
}

func TestActivitySaysWhatEachDetailWasSetTo(t *testing.T) {
	e := newDocsEnv(t)
	claude := claudeFor(e.Alex, e.AlexCol)
	text := func(s string) *string { return &s }
	for _, c := range []struct {
		edit api.PatchRequest
		want string
	}{
		{api.PatchRequest{Title: text("Gas bill")}, "Claude renamed ‘" + alexTitle + "’ to ‘Gas bill’"},
		{api.PatchRequest{Date: text("2026-02-03")}, "Claude set the date of ‘Gas bill’ to 3 Feb 2026"},
		{api.PatchRequest{Date: text("2026-03-04")}, "Claude changed the date of ‘Gas bill’ from 3 Feb 2026 to 4 Mar 2026"},
		{api.PatchRequest{Date: text("")}, "Claude cleared the date of ‘Gas bill’"},
		{api.PatchRequest{Note: text("paid")}, "Claude wrote the note of ‘Gas bill’"},
		{api.PatchRequest{Note: text("owed")}, "Claude rewrote the note of ‘Gas bill’"},
		{api.PatchRequest{Note: text("")}, "Claude cleared the note of ‘Gas bill’"},
		{api.PatchRequest{Sender: &api.SetRef{Name: "Acme"}}, "Claude set the sender of ‘Gas bill’ to ‘Acme’"},
		{api.PatchRequest{Sender: &api.SetRef{}}, "Claude cleared the sender of ‘Gas bill’"},
		{api.PatchRequest{Type: &api.SetRef{Name: "Invoice"}}, "Claude set the type of ‘Gas bill’ to ‘Invoice’"},
		{api.PatchRequest{AddPeople: []api.SetRef{{Name: "Robin"}}}, "Claude added person ‘Robin’ to ‘Gas bill’"},
		{api.PatchRequest{People: &[]api.SetRef{}}, "Claude took person ‘Robin’ off ‘Gas bill’"},
		{api.PatchRequest{AddTags: []api.SetRef{{Name: "tax"}}}, "Claude added tag ‘tax’ to ‘Gas bill’"},
	} {
		if _, _, err := e.D.Store.EditAsOne(context.Background(), claude, e.AlexDoc, c.edit); err != nil {
			t.Fatal(err)
		}
		// Every entry falls within one second, so the newest is first.
		if got := e.said(t); len(got) == 0 || got[0] != c.want {
			t.Errorf("got %q, want %q first", got, c.want)
		}
	}
}

func TestActivityKeepsANameInsideItsOwnQuotes(t *testing.T) {
	e := newDocsEnv(t)
	claude := claudeFor(e.Alex, e.AlexCol)
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claude, e.AlexDoc, api.PatchRequest{Sender: &api.SetRef{Name: "Aʼ Bʻ C❛ D❜ E’"}}); err != nil {
		t.Fatal(err)
	}
	want := "Claude set the sender of ‘" + alexTitle + "’ to ‘A' B' C' D' E'’"
	if got := e.said(t); len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Undoing a change to several documents puts different values back on them, so
// the line says only what is true of all of them, not of the last one.
func TestActivityWordsAChangeOfSeveralDocumentsForAllOfThem(t *testing.T) {
	ctx := context.Background()
	const alex, sam, robin = `{"id":1,"name":"Alex"}`, `{"id":2,"name":"Sam"}`, `{"id":3,"name":"Robin"}`
	people := func(refs ...string) string { return "[" + strings.Join(refs, ",") + "]" }
	for name, c := range map[string]struct {
		field string
		pairs [][2]string // old and new of each document's entry
		want  string
	}{
		"people set to one":                  {"person", [][2]string{{people(alex), people(robin)}, {people(), people(robin)}, {people(sam, robin), people(robin)}}, "Claude changed the people of 3 papers"},
		"people set, the last only added to": {"person", [][2]string{{people(alex), people(robin)}, {people(), people(robin)}}, "Claude changed the people of 2 papers"},
		"people cleared":                     {"person", [][2]string{{people(alex), people()}, {people(sam), people()}}, "Claude changed the people of 2 papers"},
		"people put back":                    {"person", [][2]string{{people(robin), people(alex)}, {people(robin), people()}}, "Claude changed the people of 2 papers"},
		"one person added to all":            {"person", [][2]string{{people(alex), people(alex, robin)}, {people(), people(robin)}}, "Claude added person ‘Robin’ to 2 papers"},
		"senders put back":                   {"sender", [][2]string{{robin, alex}, {robin, sam}}, "Claude changed the sender of 2 papers"},
		"one sender for all":                 {"sender", [][2]string{{alex, robin}, {sam, robin}}, "Claude set the sender of 2 papers to ‘Robin’"},
		"types put back":                     {"type", [][2]string{{robin, alex}, {robin, `null`}}, "Claude changed the type of 2 papers"},
		"moved back to several collections":  {"collection", [][2]string{{robin, `{"id":1,"name":"Home"}`}, {robin, `{"id":99,"name":"Other"}`}}, "Claude moved 2 papers to other folders"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDocsEnv(t)
			for i, p := range c.pairs {
				doc := e.addDoc(t, e.Alex, e.AlexCol, "Bill", "application/pdf", strings.Repeat(string(rune('a'+i)), 64))
				if _, err := e.D.DB.W.ExecContext(ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
					VALUES (?, strftime('%s'), ?, 1, ?, ?, ?, 'b1')`, doc, e.Alex, c.field, p[0], p[1]); err != nil {
					t.Fatal(err)
				}
			}
			if got := e.said(t); len(got) != 1 || got[0] != c.want {
				t.Errorf("said %q, want %q", got, c.want)
			}
		})
	}
}
