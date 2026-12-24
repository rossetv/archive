package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/taxonomy"
)

type claudeAnswer struct {
	Claude *claudeChanges `json:"claude"`
	Edits  *claudeChanges `json:"claude_edits"`
}

func (e *docsEnv) claudeAnswer(t *testing.T, user int64, query string) claudeAnswer {
	t.Helper()
	rec := e.call(user, "GET", "/api/activity"+query, nil)
	var out claudeAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("activity: %d %v %s", rec.Code, err, rec.Body)
	}
	return out
}

func said(c *claudeChanges) []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, r := range c.Rows {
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
		if got := said(e.claudeAnswer(t, e.Alex, "").Edits); len(got) == 0 || got[0] != c.want {
			t.Errorf("got %q, want %q first", got, c.want)
		}
	}
}

func TestActivityKeepsWhatMattersApartFromEditsOfOneDocument(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	claude.AllCollections = true
	sender := e.sender(t, e.AlexDoc, "Acme Ltd")
	bill := e.addDoc(t, e.Alex, e.AlexCol, "Bill", "application/pdf", strings.Repeat("c", 64))
	slip := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("d", 64))
	if err := e.D.Taxonomy.Delete(ctx, claude, taxonomy.Sender, sender); err != nil {
		t.Fatal(err)
	}
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{bill, slip}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}}, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.D.Store.EditAsOne(ctx, claude, bill, api.PatchRequest{Collection: &e.SamCol}); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Store.MoveToTrash(ctx, claude, slip); err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		title := fmt.Sprint("Gas bill ", i)
		if _, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{Title: &title}); err != nil {
			t.Fatal(err)
		}
	}
	got := e.claudeAnswer(t, e.Alex, "")
	matter := said(got.Claude)
	slices.Sort(matter)
	want := []string{"Added tag ‘tax’", "Deleted sender ‘Acme Ltd’", "Moved ‘Bill’ to another collection", "Moved ‘Payslip’ to Trash"}
	if !slices.Equal(matter, want) {
		t.Errorf("what matters: %q, want %q", matter, want)
	}
	if edits := said(got.Edits); len(edits) != claudeFirst || edits[0] != "Changed the title of ‘Gas bill 6’ to ‘Gas bill 7’" || !got.Edits.More {
		t.Errorf("edits: %q", edits)
	}
}

func TestActivityCanBeReadToItsEndByPages(t *testing.T) {
	e := newDocsEnv(t)
	const changes = 230
	for i := range changes {
		e.exec(t, fmt.Sprintf(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
			VALUES (%d, %d, %d, 1, 'note', '""', '"n%d"', 'b%d')`, e.AlexDoc, 1000+i, e.Alex, i, i))
	}
	var all []string
	for page := 0; ; page++ {
		got := e.claudeAnswer(t, e.Alex, fmt.Sprintf("?edits=%d", page)).Edits
		all = append(all, said(got)...)
		if got == nil || !got.More || page > changes {
			break
		}
	}
	if len(all) != changes || !strings.Contains(all[0], "‘n229’") || !strings.Contains(all[len(all)-1], "‘n0’") {
		t.Errorf("read %d of %d", len(all), changes)
	}
	// Past the end still answers, so that the reader can turn back.
	if got := e.claudeAnswer(t, e.Alex, "?edits=999999999999").Edits; got == nil || len(got.Rows) != 0 || got.More {
		t.Errorf("past the end: %+v", got)
	}
}

func TestActivityPutsChangesOlderThanAWeekOnTheOlderPages(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	for _, name := range []string{"Acme", "Acme Ltd"} {
		if _, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{Sender: &api.SetRef{Name: name}}); err != nil {
			t.Fatal(err)
		}
	}
	age := func(days int, where string) {
		e.exec(t, fmt.Sprintf(`UPDATE history SET at = %d WHERE via_claude = 1 AND %s`, time.Now().AddDate(0, 0, -days).Unix(), where))
	}
	oldest := `id = (SELECT MIN(id) FROM history WHERE via_claude = 1)`

	age(8, oldest)
	first, older := e.claudeAnswer(t, e.Alex, "").Edits, e.claudeAnswer(t, e.Alex, "?edits=1").Edits
	if got := said(first); len(got) != 1 || !strings.Contains(got[0], "‘Acme Ltd’") || !first.More {
		t.Errorf("first page: %+v", first)
	}
	if got := said(older); len(got) != 1 || !strings.Contains(got[0], "‘Acme’") || older.More {
		t.Errorf("older page: %+v", older)
	}

	age(8, "1")
	first, older = e.claudeAnswer(t, e.Alex, "").Edits, e.claudeAnswer(t, e.Alex, "?edits=1").Edits
	if first == nil || len(first.Rows) != 0 || !first.More {
		t.Errorf("first page with nothing recent: %+v", first)
	}
	if len(said(older)) != 2 || older.More {
		t.Errorf("older page with nothing recent: %+v", older)
	}
}

func TestActivityKeepsANameInsideItsOwnQuotes(t *testing.T) {
	e := newDocsEnv(t)
	claude := claudeFor(e.Alex, e.AlexCol)
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claude, e.AlexDoc, api.PatchRequest{Sender: &api.SetRef{Name: "Aʼ Bʻ C❛ D❜ E’"}}); err != nil {
		t.Fatal(err)
	}
	want := "Set sender to ‘A' B' C' D' E'’ on ‘" + alexTitle + "’"
	if got := said(e.claudeAnswer(t, e.Alex, "").Edits); len(got) != 1 || got[0] != want {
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
			if got := said(e.claudeAnswer(t, e.Alex, "").Claude); len(got) != 1 || got[0] != c.want {
				t.Errorf("said %q, want %q", got, c.want)
			}
		})
	}
}
