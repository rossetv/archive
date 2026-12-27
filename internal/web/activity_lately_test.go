package web

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

func (e *docsEnv) latelyAnswer(t *testing.T, user int64, query string) api.Lately {
	t.Helper()
	return decodeInto[api.ActivityResponse](t, e.call(user, "GET", "/api/activity"+query, nil)).Lately
}

// entryNames names each entry by what it is about.
func entryNames(l api.Lately) []string {
	var out []string
	for _, x := range l.Entries {
		if x.Document != nil {
			out = append(out, x.Document.Title)
		} else {
			out = append(out, x.Change.What)
		}
	}
	return out
}

func TestLatelyMergesDocumentsAndChangesNewestFirstHoweverManyAreAsked(t *testing.T) {
	e := newDocsEnv(t)
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	e.exec(t, `UPDATE documents SET created_at = 1`)
	// Changes and documents take turns, a month and more back, two of them in the same second.
	for i, age := range []int64{0, 2, 40, 40} {
		e.exec(t, fmt.Sprintf(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
			VALUES (%d, %d, %d, 1, 'note', '""', '"n%d"', 'b%d')`, e.AlexDoc, now-age*86400, e.Alex, i, i))
		doc := e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1))
		e.exec(t, fmt.Sprintf(`UPDATE documents SET created_at = %d WHERE id = %d`, now-(age+1)*86400, doc))
	}
	all := entryNames(e.latelyAnswer(t, e.Alex, "?count=1000"))
	want := []string{"‘n0’", "Bill 0", "‘n1’", "Bill 1", "‘n3’", "‘n2’", "Bill 3", "Bill 2"}
	if len(all) < len(want) || !slices.EqualFunc(all[:len(want)], want, strings.Contains) {
		t.Fatalf("order: %q", all)
	}
	for count := 1; count <= len(all); count++ {
		got := e.latelyAnswer(t, e.Alex, fmt.Sprint("?count=", count))
		if !slices.Equal(entryNames(got), all[:count]) || got.More != (count < len(all)) {
			t.Errorf("count %d: %q more=%t", count, entryNames(got), got.More)
		}
	}
	documents := e.latelyAnswer(t, e.Alex, "?show=documents&count=2")
	if got := entryNames(documents); !slices.Equal(got, []string{"Bill 0", "Bill 1"}) || !documents.More || !documents.Changes {
		t.Errorf("documents: %q %+v", got, documents)
	}
	changes := e.latelyAnswer(t, e.Alex, "?show=changes")
	if len(changes.Entries) != 4 || changes.More || slices.ContainsFunc(changes.Entries, func(x api.LatelyEntry) bool { return x.Document != nil }) {
		t.Errorf("changes: %q more=%t", entryNames(changes), changes.More)
	}
}

func TestLatelyReadsOnPastOnePageOfDocuments(t *testing.T) {
	e := newDocsEnv(t)
	for i := range 210 {
		e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1))
	}
	got := e.latelyAnswer(t, e.Alex, "?show=documents&count=205")
	seen := map[int64]bool{}
	for _, x := range got.Entries {
		seen[x.Document.ID] = true
	}
	if len(seen) != 205 || !got.More {
		t.Errorf("%d documents, more=%t", len(seen), got.More)
	}
}

func TestLatelyShowsNobodyADocumentOrAChangeOutOfTheirReach(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	claude.AllCollections = true
	sender := e.sender(t, e.AlexDoc, "Acme Ltd")
	if err := e.D.Taxonomy.Delete(ctx, claude, taxonomy.Sender, sender); err != nil {
		t.Fatal(err)
	}
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}}, 0); err != nil {
		t.Fatal(err)
	}
	got := e.latelyAnswer(t, e.Sam, "")
	b, _ := json.Marshal(got)
	for _, secret := range []string{alexTitle, "Acme", "tax"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("Sam reads %q: %s", secret, b)
		}
	}
	if len(e.latelyAnswer(t, e.Sam, "?show=changes").Entries) != 0 || got.More {
		t.Errorf("Sam: %s", b)
	}
	viewer := authz.Principal{UserID: e.Robin, Perms: authz.View, Collections: []int64{e.AlexCol}}
	seen, err := e.D.lately(ctx, viewer, "", 0)
	if err != nil || seen.Changes || len(seen.Entries) != 1 || seen.Entries[0].Document == nil {
		t.Errorf("someone who may only view: %+v %v", seen, err)
	}
}

func TestLatelySaysWhoMadeAChangeAndWhichChangedARuleAlone(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its main colour."}`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its colour.","name":"Shade"}`)
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claudeFor(e.Alex, e.AlexCol), e.AlexDoc, api.PatchRequest{Sender: &api.SetRef{Name: "Acme"}}); err != nil {
		t.Fatal(err)
	}
	var rules, claude []string
	for _, x := range e.latelyAnswer(t, e.Alex, "?show=changes").Entries {
		if x.Change.Rule != "" {
			rules = append(rules, x.Change.Rule+": "+x.Change.What)
		}
		if x.Change.Claude {
			claude = append(claude, x.Change.What)
		}
	}
	if len(rules) != 1 || rules[0] != key+": Changed the rule of the attribute ‘Colour’" {
		t.Errorf("rules: %q", rules)
	}
	if len(claude) != 1 || !strings.Contains(claude[0], "Acme") {
		t.Errorf("by Claude: %q", claude)
	}
}

func TestLatelyKeepsWhatEveryKindOfChangeOffers(t *testing.T) {
	e := newReprocessEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	claude.AllCollections = true
	other := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("c", 64))
	sender := e.sender(t, other, "Acme Ltd")
	if err := e.D.Taxonomy.Delete(ctx, claude, taxonomy.Sender, sender); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{Sender: &api.SetRef{Name: "Water"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Store.MoveToTrash(ctx, claude, other); err != nil {
		t.Fatal(err)
	}
	e.add(t, "Colour", "text")
	run := e.press(t, "Money: amounts in words")
	e.wrote(t, run.ID, e.AlexDoc)
	e.ok(t, 200, "POST", fmt.Sprintf("/api/reprocess/%d/stop", run.ID), "")

	var old struct {
		claudeAnswer
		People *api.ChangeList `json:"people"`
	}
	if err := json.Unmarshal(e.call(e.Alex, "GET", "/api/activity", nil).Body.Bytes(), &old); err != nil {
		t.Fatal(err)
	}
	offers := func(r api.ChangeRow) string {
		b, _ := json.Marshal(r)
		return string(b)
	}
	var want, got []string
	for _, r := range bothLists(old.Claude, old.Edits) {
		want = append(want, offers(changeRow(r)))
	}
	for _, r := range old.People.Rows {
		want = append(want, offers(r))
	}
	for _, x := range e.latelyAnswer(t, e.Alex, "?show=changes").Entries {
		got = append(got, offers(x.Change.ChangeRow))
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("lately:\n%q\nthe lists:\n%q", got, want)
	}
	all := strings.Join(got, " ")
	for _, offer := range []string{`/api/changes/`, `/api/history/`, `/api/reprocess/`, `"carry_on"`} {
		if !strings.Contains(all, offer) {
			t.Errorf("no change here offers %s: %s", offer, all)
		}
	}
}

func TestLatelyListsAChangeTakenBackOnceAsUndoneAndNotTheUndo(t *testing.T) {
	e := newAttrEnv(t)
	sender := e.sender(t, e.AlexDoc, "Acme Ltd")
	if err := e.D.Taxonomy.Delete(context.Background(), claudeFor(e.Alex, e.AlexCol), taxonomy.Sender, sender); err != nil {
		t.Fatal(err)
	}
	key := e.add(t, "Colour", "text")
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its main colour."}`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its colour."}`)
	listed := func(query string) (out []string, more bool) {
		got := e.latelyAnswer(t, e.Alex, "?show=changes"+query)
		for _, x := range got.Entries {
			out = append(out, fmt.Sprintf("%s undone=%t", x.Change.What, x.Change.Undone))
		}
		return out, got.More
	}
	// The newest change of the rule, and the change to the list, which Claude made.
	undo := func(what string) {
		t.Helper()
		changes := e.latelyAnswer(t, e.Alex, "?show=changes").Entries
		i := slices.IndexFunc(changes, func(x api.LatelyEntry) bool { return strings.HasPrefix(x.Change.What, what) })
		e.ok(t, 200, "POST", changes[i].Change.Undo, "")
	}
	undo("Changed the rule")
	undo("Deleted sender")
	want := []string{
		"Changed the rule of the attribute ‘Colour’ undone=true",
		"Changed the rule of the attribute ‘Colour’ undone=false",
		"Added the attribute ‘Colour’ undone=false",
		"Deleted sender ‘Acme Ltd’ undone=true",
	}
	got, more := listed("")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || more {
		t.Errorf("changes: %q more=%t", got, more)
	}
	// The undos take no place in a list cut short.
	if got, more := listed("&count=4"); len(got) != 4 || more {
		t.Errorf("four of four: %q more=%t", got, more)
	}
}

func TestLatelyNamesTheSameRowsHoweverManyAreAsked(t *testing.T) {
	e := newDocsEnv(t)
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	// Two people use Claude, and the second only long ago.
	for i, user := range []int64{e.Alex, e.Alex, e.Robin} {
		e.exec(t, fmt.Sprintf(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
			VALUES (%d, %d, %d, 1, 'note', '""', '"n%d"', 'b%d')`, e.AlexDoc, now-int64(i), user, i, i))
	}
	who := func(query string) (out []string) {
		for _, x := range e.latelyAnswer(t, e.Alex, "?show=changes"+query).Entries {
			out = append(out, x.Change.Who)
		}
		return out
	}
	few, all := who("&count=1"), who("&count=30")
	if !slices.Equal(all, []string{"Alex", "Alex", "Robin"}) || !slices.Equal(few, all[:1]) {
		t.Errorf("one asked: %q, thirty asked: %q", few, all)
	}
}
