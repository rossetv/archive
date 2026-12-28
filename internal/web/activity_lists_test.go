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
		{api.PatchRequest{Title: text("Gas bill")}, "Changed the title of ‘" + alexTitle + "’ to ‘Gas bill’"},
		{api.PatchRequest{Date: text("2026-02-03")}, "Set date to ‘2026-02-03’ on ‘Gas bill’"},
		{api.PatchRequest{Date: text("")}, "Cleared the date on ‘Gas bill’"},
		{api.PatchRequest{Note: text("paid")}, "Set note to ‘paid’ on ‘Gas bill’"},
		{api.PatchRequest{Note: text("")}, "Cleared the note on ‘Gas bill’"},
		{api.PatchRequest{Sender: &api.SetRef{Name: "Acme"}}, "Set sender to ‘Acme’ on ‘Gas bill’"},
		{api.PatchRequest{Sender: &api.SetRef{}}, "Cleared the sender on ‘Gas bill’"},
		{api.PatchRequest{Type: &api.SetRef{Name: "Invoice"}}, "Set type to ‘Invoice’ on ‘Gas bill’"},
		{api.PatchRequest{AddPeople: []api.SetRef{{Name: "Robin"}}}, "Added ‘Robin’ to people on ‘Gas bill’"},
		{api.PatchRequest{People: &[]api.SetRef{}}, "Removed ‘Robin’ from people on ‘Gas bill’"},
		{api.PatchRequest{AddTags: []api.SetRef{{Name: "tax"}}}, "Added tag ‘tax’ on ‘Gas bill’"},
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
	want := "Set sender to ‘A' B' C' D' E'’ on ‘" + alexTitle + "’"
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
		"people set to one":                  {"person", [][2]string{{people(alex), people(robin)}, {people(), people(robin)}, {people(sam, robin), people(robin)}}, "Set people to ‘Robin’"},
		"people set, the last only added to": {"person", [][2]string{{people(alex), people(robin)}, {people(), people(robin)}}, "Set people to ‘Robin’"},
		"people cleared":                     {"person", [][2]string{{people(alex), people()}, {people(sam), people()}}, "Cleared people"},
		"people put back":                    {"person", [][2]string{{people(robin), people(alex)}, {people(robin), people()}}, "Changed people"},
		"one person added to all":            {"person", [][2]string{{people(alex), people(alex, robin)}, {people(), people(robin)}}, "Added ‘Robin’ to people"},
		"senders put back":                   {"sender", [][2]string{{robin, alex}, {robin, sam}}, "Changed sender"},
		"one sender for all":                 {"sender", [][2]string{{alex, robin}, {sam, robin}}, "Set sender to ‘Robin’"},
		"types put back":                     {"type", [][2]string{{robin, alex}, {robin, `null`}}, "Changed type"},
		"moved back to several collections":  {"collection", [][2]string{{robin, `{"id":1,"name":"Home"}`}, {robin, `{"id":99,"name":"Other"}`}}, "Moved documents"},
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
