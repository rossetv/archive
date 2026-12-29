package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

func (e *docsEnv) latelyAnswer(t *testing.T, user int64, query string) api.Lately {
	t.Helper()
	return decodeInto[api.ActivityResponse](t, e.call(user, "GET", "/api/activity"+query, nil)).Lately
}

// madeChange is one change as the tests read it.
type madeChange struct {
	ID, At, What, Who, Undo string
	Documents               int
	Trash, Undone, Replaced bool
	Run                     int64
	Again                   []api.RunAgain
}

const (
	madeByPeople = 1 << iota
	madeByClaude
	madeByAnyone = madeByPeople | madeByClaude
)

// eachChange is every change p is told of by these makers, newest first, each
// worded as a line of its own.
func (e *docsEnv) eachChange(t *testing.T, p authz.Principal, by int) []madeChange {
	t.Helper()
	ctx := context.Background()
	set, err := attributes.Load(ctx, e.DB.R)
	if err != nil {
		t.Fatal(err)
	}
	where, args := claudeScope(p, set)
	changes, err := e.D.newestChanges(ctx, p, where, args, latelyMost, &sql.NullBool{})
	if err != nil {
		t.Fatal(err)
	}
	var lines []*changeLine
	for _, c := range changes {
		lines = append(lines, &changeLine{changes: []claudeEntry{c}})
	}
	f, err := e.D.lineFacts(ctx, p, set, where, args, lines)
	if err != nil {
		t.Fatal(err)
	}
	var out []madeChange
	for i, l := range lines {
		maker := madeByPeople
		if changes[i].claude {
			maker = madeByClaude
		}
		if by&maker == 0 {
			continue
		}
		c, err := e.D.wholeLine(ctx, f, l)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, madeChange{ID: c.ID, At: c.At, What: c.What, Documents: c.Documents, Who: c.Who, Trash: c.Trash,
			Undone: c.Undone, Undo: c.Undo, Replaced: c.Replaced, Run: c.Run, Again: c.Again})
	}
	return out
}

func (e *docsEnv) principal(t *testing.T, user int64) authz.Principal {
	t.Helper()
	p, err := e.Auth.PrincipalFor(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// peopleRows are the changes Alex made, or anybody else, without Claude.
func (e *docsEnv) peopleRows(t *testing.T) []madeChange {
	t.Helper()
	return e.eachChange(t, e.principal(t, e.Alex), madeByPeople)
}

// entryNames names each entry by what it is about.
func entryNames(l api.Lately) []string {
	var out []string
	for _, x := range l.Entries {
		if x.Document != nil {
			out = append(out, x.Document.Title)
		} else {
			out = append(out, x.Line.ID)
		}
	}
	return out
}

func TestLatelyMergesDocumentsAndChangesNewestFirstHoweverManyAreAsked(t *testing.T) {
	e := newDocsEnv(t)
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	e.exec(t, `UPDATE documents SET created_at = 1`)
	// Changes and documents take turns, a month and more back, two of them in the same second.
	// The last is another person's, so that no two of them make a group.
	for i, age := range []int64{0, 2, 40, 40} {
		user := []int64{e.Alex, e.Alex, e.Alex, e.Robin}[i]
		e.exec(t, fmt.Sprintf(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
			VALUES (%d, %d, %d, 1, 'note', '""', '"n%d"', 'b%d')`, e.AlexDoc, now-age*86400, user, i, i))
		doc := e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1))
		e.exec(t, fmt.Sprintf(`UPDATE documents SET created_at = %d WHERE id = %d`, now-(age+1)*86400, doc))
	}
	all := entryNames(e.latelyAnswer(t, e.Alex, "?count=1000"))
	want := []string{"b0", "Bill 0", "b1", "Bill 1", "b3", "b2", "Bill 3", "Bill 2"}
	if len(all) < len(want) || !slices.Equal(all[:len(want)], want) {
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
	view, err := e.D.newest(ctx, viewer, "", 0, 0)
	seen := view.lately
	if err != nil || seen.Changes || len(seen.Entries) != 1 || seen.Entries[0].Document == nil {
		t.Errorf("someone who may only view: %+v %v", seen, err)
	}
}

func TestLatelySaysWhoMadeALine(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its main colour."}`)
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claudeFor(e.Alex, e.AlexCol), e.AlexDoc, api.PatchRequest{Sender: &api.SetRef{Name: "Acme"}}); err != nil {
		t.Fatal(err)
	}
	for _, x := range e.latelyAnswer(t, e.Alex, "?show=changes").Entries {
		// One person alone uses Claude here, so theirs say nobody.
		want, who := e.Alex, "Alex"
		if x.Line.Claude {
			want, who = 0, ""
		}
		if x.Line.Maker != want || x.Line.Who != who {
			t.Errorf("maker of %q: %d %q, want %d", x.Line.What, x.Line.Maker, x.Line.Who, want)
		}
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

	var all string
	for _, c := range e.eachChange(t, e.principal(t, e.Alex), madeByAnyone) {
		b, _ := json.Marshal(c)
		all += string(b)
	}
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
	rows := func() []madeChange { return e.eachChange(t, e.principal(t, e.Alex), madeByAnyone) }
	// The newest change of the rule, and the change to the list, which Claude made.
	undo := func(what string) {
		t.Helper()
		changes := rows()
		i := slices.IndexFunc(changes, func(c madeChange) bool { return strings.Contains(c.What, what) })
		e.ok(t, 200, "POST", changes[i].Undo, "")
	}
	undo("the rule")
	undo("deleted sender")
	var got []string
	for _, c := range rows() {
		got = append(got, fmt.Sprintf("%s undone=%t", c.What, c.Undone))
	}
	want := []string{
		"Reworded the rule of ‘Colour’ undone=true",
		"Reworded the rule of ‘Colour’ undone=false",
		"Added the attribute ‘Colour’ undone=false",
		"Claude deleted sender ‘Acme Ltd’ undone=true",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("changes: %q", got)
	}
}

func TestLatelyNamesTheSameRowsHoweverManyAreAsked(t *testing.T) {
	e := newDocsEnv(t)
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	// Two people use Claude, and the second only long ago.
	for i, user := range []int64{e.Alex, e.Alex, e.Robin} {
		e.exec(t, fmt.Sprintf(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
			VALUES (%d, %d, %d, 1, 'note', '""', '"n%d"', 'b%d')`, e.AlexDoc, now-int64(i)*3600, user, i, i))
	}
	who := func(query string) (out []string) {
		for _, x := range e.latelyAnswer(t, e.Alex, "?show=changes"+query).Entries {
			out = append(out, x.Line.Who)
		}
		return out
	}
	few, all := who("&count=1"), who("&count=30")
	if !slices.Equal(all, []string{"Alex", "Alex", "Robin"}) || !slices.Equal(few, all[:1]) {
		t.Errorf("one asked: %q, thirty asked: %q", few, all)
	}
}

// claudeEdit records a change of Claude's to doc, made for user at that second, that what names.
func (e *docsEnv) claudeEdit(t *testing.T, doc, user, at int64, what string) {
	t.Helper()
	e.exec(t, fmt.Sprintf(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
		VALUES (%d, %d, %d, 1, 'note', '""', '"%s"', '%s')`, doc, at, user, what, what))
}

// notes names each entry as entryNames does, a change to a note by the note alone.
func notes(l api.Lately) []string {
	out := entryNames(l)
	for i, name := range out {
		if _, after, ok := strings.Cut(name, "‘"); ok {
			out[i], _, _ = strings.Cut(after, "’")
		}
	}
	return out
}

func TestLatelyGivesALineItHasBegunWhole(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	for _, end := range []string{"another person's change", "more than ten minutes"} {
		e := newDocsEnv(t)
		e.exec(t, fmt.Sprintf(`UPDATE documents SET created_at = %d, title = 'Bill' WHERE id = %d`, now-90, e.AlexDoc))
		e.exec(t, `UPDATE documents SET created_at = 1, title = 'Old' WHERE id <> `+fmt.Sprint(e.AlexDoc))
		for i := range int64(8) {
			e.claudeEdit(t, e.AlexDoc, e.Alex, now-i*500, fmt.Sprint("n", i))
		}
		if end == "more than ten minutes" {
			e.claudeEdit(t, e.AlexDoc, e.Alex, now-3500-601, "before")
		} else {
			e.claudeEdit(t, e.AlexDoc, e.Robin, now-3600, "other")
			e.claudeEdit(t, e.AlexDoc, e.Alex, now-3660, "before")
		}

		// The line is whole, past the document, and counts as one of those asked for.
		for _, query := range []string{"?show=changes&count=1", "?count=1"} {
			got := e.latelyAnswer(t, e.Alex, query)
			if len(got.Entries) != 1 || got.Entries[0].Line.ID != "n0" || got.Entries[0].Line.First != "n7" || got.Entries[0].Line.Changes != 8 || !got.More {
				t.Errorf("%s, %s: %q %+v more=%t", end, query, notes(got), got.Entries[0].Line, got.More)
			}
		}
		// What Show older asks for next has it all, once.
		all := notes(e.latelyAnswer(t, e.Alex, "?count=100"))
		if older := notes(e.latelyAnswer(t, e.Alex, "?count=31")); !slices.Equal(older, all) || !slices.Contains(all, "Bill") {
			t.Errorf("%s, older: %q, want %q", end, older, all)
		}
	}
}

func TestLatelyAddsNothingToAGroupThatTheReaderMayNotHearOf(t *testing.T) {
	e := newDocsEnv(t)
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	e.claudeEdit(t, e.AlexDoc, e.Alex, now, "seen")
	e.claudeEdit(t, e.SamDoc, e.Alex, now-60, "hidden")
	e.claudeEdit(t, e.AlexDoc, e.Alex, now-120, "seen too")
	reader := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.AlexCol}}
	all, err := e.D.newest(context.Background(), reader, "changes", 1, 0)
	got := all.lately
	if err != nil || !slices.Equal(notes(got), []string{"seen"}) || got.Entries[0].Line.First != "seen too" || got.Entries[0].Line.Changes != 2 || got.More {
		t.Errorf("%q more=%t %v", notes(got), got.More, err)
	}
}

func TestLatelyGoesBackAsFarAsItIsAsked(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1005)
		INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch)
		SELECT %d, i * 3600, %d, 1, 'note', '""', '"x"', 'b' || i FROM n`, e.AlexDoc, e.Alex))
	got := e.latelyAnswer(t, e.Alex, "?show=changes&count=1030")
	if len(got.Entries) != 1005 || got.More {
		t.Errorf("%d changes, more=%t", len(got.Entries), got.More)
	}
}

func TestLatelyKeepsWhatWasShownHoweverMuchHasArrivedSince(t *testing.T) {
	e := newDocsEnv(t)
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()
	e.exec(t, `UPDATE documents SET created_at = 1`)
	e.claudeEdit(t, e.AlexDoc, e.Alex, now, "newer")
	e.claudeEdit(t, e.AlexDoc, e.Robin, now-60, "group")
	e.claudeEdit(t, e.AlexDoc, e.Robin, now-120, "group too")
	shown := e.latelyAnswer(t, e.Alex, "?count=2")
	from := "&from=" + url.QueryEscape(shown.Entries[len(shown.Entries)-1].At)

	// More arrive at once than the group has rows, so that all of it is past the count.
	var arrived []string
	for i := range 5 {
		arrived = append(arrived, fmt.Sprint("Bill ", 4-i))
		doc := e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1))
		e.exec(t, fmt.Sprintf(`UPDATE documents SET created_at = %d WHERE id = %d`, now+int64(i)+1, doc))
	}
	want := append(arrived, "newer", "group")
	got := e.latelyAnswer(t, e.Alex, "?count=2"+from)
	if !slices.Equal(notes(got), want) || !got.More {
		t.Errorf("%q more=%t, want %q", notes(got), got.More, want)
	}
	// A time that is no time asks for nothing more.
	if got := e.latelyAnswer(t, e.Alex, "?count=2&from=soon"); len(got.Entries) != 2 {
		t.Errorf("%q", notes(got))
	}
}
