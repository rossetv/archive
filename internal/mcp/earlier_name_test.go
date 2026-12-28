package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/api"
)

const until = " until Claude renamed it in the last day)"

// refusing is a fixture's session with a person who says no to every question.
func (f *fixture) refusing(t *testing.T) (*sdk.ClientSession, func(tool string, args m) string) {
	t.Helper()
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	return cs, func(tool string, args m) string {
		t.Helper()
		was := len(who.asked)
		text, _ := call(t, cs, tool, args)
		if len(who.asked) != was+1 {
			t.Fatalf("%s: not asked: %s", tool, text)
		}
		return who.asked[was]
	}
}

func rename(t *testing.T, cs *sdk.ClientSession, kind string, id int64, name string) {
	t.Helper()
	if text, isErr := call(t, cs, "rename_value", m{"kind": kind, "id": id, "name": name}); isErr {
		t.Fatalf("rename: %s", text)
	}
}

func TestAQuestionGivesTheNameAValueHadBeforeClaudeRenamedIt(t *testing.T) {
	f := newFixture(t)
	bills := f.secondTag(t)
	third := f.insert(t, `INSERT INTO tags (name) VALUES ('third')`)
	f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, third)
	cs, asks := f.refusing(t)
	rename(t, cs, "tag", f.AlexTag, "misc")
	rename(t, cs, "tag", f.AlexTag, "old stuff")
	rename(t, cs, "tag", bills, "other")
	was := "‘old stuff’ (called ‘" + alexTag + "’" + until
	target := "‘other’ (called ‘bills’" + until
	for _, c := range []struct {
		tool string
		args m
		want []string
	}{
		{"delete_value", m{"kind": "tag", "id": f.AlexTag}, []string{"tag " + was}},
		{"merge_values", m{"kind": "tag", "from_id": f.AlexTag, "into_id": bills}, []string{"tag " + was, "into " + target}},
		{"merge_values", m{"kind": "tag", "from_ids": []int64{f.AlexTag, third}, "into_id": bills},
			[]string{was, "into " + target}},
		{"rename_value", m{"kind": "tag", "id": f.AlexTag, "name": "other"}, []string{"tag " + was, "to " + target}},
	} {
		words := asks(c.tool, c.args)
		for _, want := range c.want {
			if !strings.Contains(words, want) {
				t.Errorf("%s: %q lacks %q", c.tool, words, want)
			}
		}
	}
}

func TestANameThatIsAPersonsOrBackOrOldIsShownAsItIs(t *testing.T) {
	for name, then := range map[string]func(t *testing.T, f *fixture, cs *sdk.ClientSession, advance func(time.Duration)){
		"a person renamed it since": func(t *testing.T, f *fixture, _ *sdk.ClientSession, _ func(time.Duration)) {
			if _, _, err := f.Deps.Taxonomy.Rename(context.Background(), byPerson(f.Alex), "tag", f.AlexTag, "theirs"); err != nil {
				t.Fatal(err)
			}
		},
		"Claude renamed it back": func(t *testing.T, f *fixture, cs *sdk.ClientSession, _ func(time.Duration)) {
			rename(t, cs, "tag", f.AlexTag, alexTag)
		},
		"a day has passed": func(_ *testing.T, _ *fixture, _ *sdk.ClientSession, advance func(time.Duration)) {
			advance(25 * time.Hour)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			advance := f.clock()
			cs, asks := f.refusing(t)
			rename(t, cs, "tag", f.AlexTag, "misc")
			then(t, f, cs, advance)
			if words := asks("delete_value", m{"kind": "tag", "id": f.AlexTag}); strings.Contains(words, "called") {
				t.Errorf("asked %q", words)
			}
		})
	}
}

func TestAQuestionGivesTheTitleADocumentHadBeforeClaudeRetitledIt(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	cs, asks := f.refusing(t)
	for _, title := range []string{"scan", "junk"} {
		if text, isErr := call(t, cs, "edit_document", m{"id": ids[0], "title": title}); isErr {
			t.Fatalf("retitle: %s", text)
		}
	}
	want := "‘junk’ (called ‘Payslip’" + until
	if words := asks("bulk_edit", m{"ids": ids, "op": "trash"}); !strings.Contains(words, want) {
		t.Errorf("asked %q", words)
	}
	// A title a person gave since is theirs.
	title := "Kept"
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), ids[0], api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if words := asks("bulk_edit", m{"ids": ids, "op": "trash"}); strings.Contains(words, "called") {
		t.Errorf("after a person: %q", words)
	}
}

func TestAQuestionAboutDetailsGivesEarlierValueNames(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	for _, id := range ids {
		f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, id, f.AlexTag)
		exec(t, f, `UPDATE documents SET sender_id = ? WHERE id = ?`, f.AlexSender, id)
	}
	other := f.insert(t, `INSERT INTO senders (name) VALUES ('Bright Water')`)
	exec(t, f, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, sender_id, source, created_at, updated_at)
		VALUES (?, ?, 'x', 'ready', 'x.pdf', 'application/pdf', ?, ?, 'upload', 1, 1)`, f.AlexCol, f.Alex.UserID, strings.Repeat("c", 64), other)
	bills := f.secondTag(t)
	cs, asks := f.refusing(t)
	rename(t, cs, "tag", bills, "extra")
	rename(t, cs, "tag", f.AlexTag, "misc")
	rename(t, cs, "sender", other, "nobody")
	tag, sender := "‘misc’ (called ‘"+alexTag+"’"+until, "‘nobody’ (called ‘Bright Water’"+until
	if words := asks("bulk_edit", m{"ids": ids, "op": "remove_tag", "value": m{"id": f.AlexTag}}); !strings.Contains(words, "take the tag "+tag+" off") {
		t.Errorf("tag off: %q", words)
	}
	for _, value := range []m{{"id": other}, {"name": "nobody"}} {
		if words := asks("bulk_edit", m{"ids": ids, "op": "set_sender", "value": value}); !strings.Contains(words, "to "+sender) {
			t.Errorf("set sender %v: %q", value, words)
		}
	}
	// One edit is asked about once ten documents have lost details today.
	if text, isErr := call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "remove_tag", "value": m{"id": f.AlexTag}}); isErr {
		t.Fatalf("remove: %s", text)
	}
	words := asks("edit_document", m{"id": ids[10], "sender": m{"id": other}, "remove_tag_ids": []int64{f.AlexTag}, "add_tags": []m{{"id": bills}}})
	for _, want := range []string{"sender to " + sender, "tag " + tag + " taken off", "tag ‘extra’ (called ‘bills’" + until + " added"} {
		if !strings.Contains(words, want) {
			t.Errorf("edit: %q lacks %q", words, want)
		}
	}
}

func TestAnUndoQuestionGivesTheEarlierNameOfTheValueItBringsBack(t *testing.T) {
	f := newFixture(t)
	cs, asks := f.refusing(t)
	rename(t, cs, "sender", f.AlexSender, "nobody")
	none := api.SetRef{}
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), f.AlexDoc, api.PatchRequest{Sender: &none}); err != nil {
		t.Fatal(err)
	}
	var entry int64
	if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = 'sender'`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	want := "goes back to ‘nobody’ (called ‘" + alexSender + "’" + until
	if words := asks("undo", m{"history_id": entry}); !strings.Contains(words, want) {
		t.Errorf("asked %q", words)
	}
}

// age puts every change made so far three days back.
func (f *fixture) age(t *testing.T) {
	t.Helper()
	exec(t, f, `UPDATE value_changes SET at = at - 259200`)
	exec(t, f, `UPDATE history SET at = at - 259200`)
}

func TestAnOldRenameUndoneTodayGivesTheNameItTookAway(t *testing.T) {
	f := newFixture(t)
	cs, asks := f.refusing(t)
	rename(t, cs, "tag", f.AlexTag, "misc")
	text, isErr := call(t, cs, "rename_value", m{"kind": "tag", "id": f.AlexTag, "name": alexTag})
	if isErr {
		t.Fatalf("rename back: %s", text)
	}
	f.age(t)
	if text, isErr := call(t, cs, "undo", m{"batch": batchOf(t, text)}); isErr {
		t.Fatalf("undo: %s", text)
	}
	want := "‘misc’ (called ‘" + alexTag + "’" + until
	if words := asks("delete_value", m{"kind": "tag", "id": f.AlexTag}); !strings.Contains(words, want) {
		t.Errorf("asked %q", words)
	}
}

func TestAnOldRetitleUndoneTodayGivesTheTitleItTookAway(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	cs, asks := f.refusing(t)
	var text string
	for _, title := range []string{"junk", "Payslip"} {
		var isErr bool
		if text, isErr = call(t, cs, "edit_document", m{"id": ids[0], "title": title}); isErr {
			t.Fatalf("retitle: %s", text)
		}
	}
	f.age(t)
	if text, isErr := call(t, cs, "undo", m{"batch": batchOf(t, text)}); isErr {
		t.Fatalf("undo: %s", text)
	}
	// The history does not say who undid it.
	want := "‘junk’ (called ‘Payslip’ until the last day)"
	if words := asks("bulk_edit", m{"ids": ids, "op": "trash"}); !strings.Contains(words, want) {
		t.Errorf("asked %q", words)
	}
}

func TestANewValueOnAReusedIdHasNoEarlierName(t *testing.T) {
	f := newFixture(t)
	cs, asks := f.refusing(t)
	rename(t, cs, "tag", f.AlexTag, "misc")
	if err := f.Deps.Taxonomy.Delete(context.Background(), byPerson(f.Alex), "tag", f.AlexTag); err != nil {
		t.Fatal(err)
	}
	exec(t, f, `INSERT INTO tags (id, name) VALUES (?, 'fresh')`, f.AlexTag)
	exec(t, f, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, f.AlexTag)
	if words := asks("delete_value", m{"kind": "tag", "id": f.AlexTag}); strings.Contains(words, "called") {
		t.Errorf("asked %q", words)
	}
}
