package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// byPerson is p acting in the app and not through Claude.
func byPerson(p authz.Principal) authz.Principal {
	p.ViaClaude = false
	return p
}

func (f *fixture) byHand(t *testing.T, op string, ids []int64, v *api.SetRef) string {
	t.Helper()
	r, err := f.Deps.Store.Bulk(context.Background(), byPerson(f.Alex), api.BulkRequest{IDs: ids, Op: op, Value: v}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r.Batch
}

func (f *fixture) titled(t *testing.T, title string) (entry int64) {
	t.Helper()
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), f.AlexDoc, api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = 'title'`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestUndoingWhatAPersonDidIsAlwaysAskedAboutAndRecorded(t *testing.T) {
	f := newFixture(t)
	entry := f.titled(t, "By hand")
	srv := f.serve(t)
	who := &person{action: "decline"}
	cs := dial(t, srv, "alex-token", who.options())
	title := func(want string) int {
		return f.count(t, `SELECT COUNT(*) FROM documents WHERE id = ? AND title = ?`, f.AlexDoc, want)
	}
	if _, isErr := call(t, cs, "undo", m{"history_id": entry}); !isErr || title("By hand") != 1 {
		t.Fatal("undone after a no")
	}
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "a change you made to ‘By hand’: its title goes back to ‘"+alexTitle+"’") {
		t.Fatalf("asked %q", who.asked)
	}
	if text, isErr := call(t, dial(t, srv, "alex-token", nil), "undo", m{"history_id": entry}); !isErr || !strings.Contains(text, "in Archive") || title("By hand") != 1 {
		t.Fatalf("an app that cannot ask: %s", text)
	}
	who.action = "accept"
	text, isErr := call(t, cs, "undo", m{"history_id": entry})
	if isErr || title(alexTitle) != 1 {
		t.Fatal(text)
	}
	batch := batchOf(t, text)
	if n := f.count(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND via_claude = 1 AND user_id = ? AND field = 'title' AND new = ?`, batch, f.Alex.UserID, `"`+alexTitle+`"`); n != 1 {
		t.Fatalf("%d entries of Claude's", n)
	}
	if _, err := f.Deps.Store.UndoBatch(context.Background(), byPerson(f.Alex), batch); err != nil || title("By hand") != 1 {
		t.Errorf("not put back: %v", err)
	}
}

func TestUndoingAPersonsBatchCountsLikeTheToolThatWouldDoIt(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 12, home)
	trashed := f.byHand(t, "trash", ids[:4], nil)
	moved := f.byHand(t, "set_collection", ids[4:8], &api.SetRef{ID: f.AlexCol})
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	for i, batch := range []string{trashed, moved} {
		if text, isErr := call(t, cs, "undo", m{"batch": batch}); isErr {
			t.Fatal(text)
		}
		if len(who.asked) != i+1 || !strings.Contains(who.asked[i], "a change you made to 4 documents") || !strings.Contains(who.asked[i], "Other people") {
			t.Fatalf("asked %q", who.asked)
		}
	}
	if n := f.count(t, `SELECT COUNT(*) FROM history WHERE via_claude = 1 AND batch IS NOT NULL AND undone_at IS NULL AND field IN ('restored', 'collection')`); n != 8 {
		t.Errorf("%d entries of Claude's", n)
	}
	f.claudeDid(t, moveCap-9, "restored", 0)
	if text, isErr := call(t, cs, "undo", m{"batch": f.byHand(t, "trash", ids[8:10], nil)}); !isErr || !strings.Contains(text, "no such cap") {
		t.Errorf("over the cap: %s", text)
	}
}

func TestClaudeUndoesItsOwnChangesWithoutAQuestion(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 40, home)
	live := func() int {
		return f.count(t, `SELECT COUNT(*) FROM documents WHERE collection_id = ? AND trashed_at IS NULL`, home)
	}
	cs := dial(t, f.serve(t), "alex-token", nil)
	for _, args := range []m{{"ids": ids, "op": "trash"}, {"ids": ids, "op": "set_collection", "value": m{"id": f.AlexCol}}} {
		text, isErr := call(t, cs, "bulk_edit", args)
		if isErr || live() != 0 {
			t.Fatal(text)
		}
		if text, isErr = call(t, cs, "undo", m{"batch": batchOf(t, text)}); isErr || live() != 40 {
			t.Fatalf("%v: %d back: %s", args["op"], live(), text)
		}
	}
	// It takes nothing from what may still be moved where others read.
	if text, isErr := call(t, cs, "bulk_edit", m{"ids": f.docs(t, 10, f.AlexCol), "op": "set_collection", "value": m{"id": home}}); isErr {
		t.Error(text)
	}
}

func TestUndoingAPersonsListChangeIsAskedAbout(t *testing.T) {
	f := newFixture(t)
	bills := f.secondTag(t)
	if err := f.Deps.Taxonomy.Merge(context.Background(), byPerson(f.Alex), "tag", bills, f.AlexTag); err != nil {
		t.Fatal(err)
	}
	var batch string
	if err := f.DB.R.QueryRow(`SELECT batch FROM value_changes`).Scan(&batch); err != nil {
		t.Fatal(err)
	}
	srv := f.serve(t)
	who := &person{action: "decline"}
	cs := dial(t, srv, "alex-token", who.options())
	back := func() int { return f.count(t, `SELECT COUNT(*) FROM tags WHERE name = 'bills'`) }
	if _, isErr := call(t, cs, "undo", m{"batch": batch}); !isErr || back() != 0 || len(who.asked) != 1 || !strings.Contains(who.asked[0], "you made: the merge of ‘bills’ into ‘"+alexTag+"’") {
		t.Fatalf("asked %q", who.asked)
	}
	if text, isErr := call(t, dial(t, srv, "alex-token", nil), "undo", m{"batch": batch}); !isErr || back() != 0 {
		t.Fatalf("an app that cannot ask: %s", text)
	}
	who.action = "accept"
	if text, isErr := call(t, cs, "undo", m{"batch": batch}); isErr || back() != 1 {
		t.Error(text)
	}
}

func TestSeveralValuesAreMergedOrDeletedUnderOneQuestionAndOneUndo(t *testing.T) {
	for tool, args := range map[string]func(ids []int64, into int64) m{
		"merge_values": func(ids []int64, into int64) m { return m{"kind": "tag", "from_ids": ids, "into_id": into} },
		"delete_value": func(ids []int64, _ int64) m { return m{"kind": "tag", "ids": ids} },
	} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			var ids []int64
			for _, name := range []string{"one", "two", "three"} {
				id := f.insert(t, `INSERT INTO tags (name) VALUES (?)`, name)
				f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, id)
				ids = append(ids, id)
			}
			left := func() int { return f.count(t, `SELECT COUNT(*) FROM tags WHERE name IN ('one', 'two', 'three')`) }
			who := &person{action: "decline"}
			cs := dial(t, f.serve(t), "alex-token", who.options())
			if _, isErr := call(t, cs, tool, args(ids, f.AlexTag)); !isErr || left() != 3 {
				t.Fatal("made after a no")
			}
			for _, name := range []string{"‘one’", "‘two’", "‘three’"} {
				if len(who.asked) != 1 || !strings.Contains(who.asked[0], name) {
					t.Fatalf("asked %q", who.asked)
				}
			}
			who.action = "accept"
			text, isErr := call(t, cs, tool, args(ids, f.AlexTag))
			if isErr || left() != 0 {
				t.Fatal(text)
			}
			if text, isErr := call(t, cs, "undo", m{"batch": batchOf(t, text)}); isErr || left() != 3 || len(who.asked) != 2 {
				t.Errorf("undo: %d back, asked %d times: %s", left(), len(who.asked), text)
			}
			if n := f.count(t, `SELECT COUNT(*) FROM document_tags WHERE document_id = ?`, f.AlexDoc); n != 4 {
				t.Errorf("%d tags on the document", n)
			}
			if text, isErr := call(t, cs, tool, args(append(ids, 987654), f.AlexTag)); !isErr || left() != 3 {
				t.Errorf("with one that is not there: %s", text)
			}
			f.insert(t, `INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, documents)
				SELECT 'x' || value, unixepoch(), ?, 1, 'tag', 'delete', 999, 'x', 0 FROM json_each(?)`, f.Alex.UserID, "["+numbers(listCap-8)+"]")
			if text, isErr := call(t, cs, tool, args(ids, f.AlexTag)); !isErr || !strings.Contains(text, "no such cap") || left() != 3 {
				t.Errorf("more than the cap leaves: %s", text)
			}
		})
	}
}

func TestAMergeWithoutATargetRemovesNothing(t *testing.T) {
	f := newFixture(t)
	text, isErr := call(t, f.session(t, f.Alex), "merge_values", m{"kind": "tag", "from_id": f.AlexTag, "into_id": 0})
	if !isErr || f.count(t, `SELECT COUNT(*) FROM tags WHERE id = ?`, f.AlexTag) != 1 {
		t.Error(text)
	}
}

func TestAListChangeOfSeveralTakesAtMostTwenty(t *testing.T) {
	f := newFixture(t)
	ids := []int64{f.AlexTag}
	for i := range listMost {
		id := f.insert(t, `INSERT INTO tags (name) VALUES (?)`, itoa(int64(i)))
		f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, id)
		ids = append(ids, id)
	}
	cs := f.session(t, f.Alex)
	if text, isErr := call(t, cs, "delete_value", m{"kind": "tag", "ids": ids}); !isErr || f.count(t, `SELECT COUNT(*) FROM tags`) != listMost+1 {
		t.Fatal(text)
	}
	if text, isErr := call(t, cs, "delete_value", m{"kind": "tag", "ids": ids[1:]}); isErr {
		t.Error(text)
	}
}

func numbers(n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = itoa(int64(i))
	}
	return strings.Join(out, ",")
}

func TestWhatClaudeDidForSomeoneElseIsAskedAbout(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	sam := f.Sam
	sam.Collections = append(sam.Collections, home)
	ids := f.docs(t, 1, home)
	r, err := f.Deps.Store.Bulk(context.Background(), sam, api.BulkRequest{IDs: ids, Op: "add_tag", Value: &api.SetRef{Name: "x"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	who := &person{action: "decline"}
	if _, isErr := call(t, dial(t, f.serve(t), "alex-token", who.options()), "undo", m{"batch": r.Batch}); !isErr || len(who.asked) != 1 || !strings.Contains(who.asked[0], "Claude, for ‘Sam’, made to ‘Payslip’: its tags are cleared") {
		t.Errorf("asked %q", who.asked)
	}
	who.action = "accept"
	if text, isErr := call(t, dial(t, f.serve(t), "alex-token", who.options()), "undo", m{"batch": r.Batch}); isErr || f.count(t, `SELECT COUNT(*) FROM history WHERE user_id = ? AND via_claude = 1 AND field = 'tags' AND batch IS NOT NULL`, f.Alex.UserID) != 1 {
		t.Errorf("not recorded as Alex's: %s", text)
	}
}

func TestAQuestionNamesNoDocumentToAnAccountThatMayNotView(t *testing.T) {
	f := newFixture(t)
	blind := f.Alex
	blind.Perms = authz.Trash | authz.Edit | authz.Restore
	f.Deps.Verifier.(tokenVerifier).by["blind-token"] = blind
	who := &person{action: "accept"}
	text, isErr := call(t, dial(t, f.serve(t), "blind-token", who.options()), "bulk_edit", m{"ids": f.docs(t, 11, f.AlexCol), "op": "trash"})
	if !isErr || len(who.asked) != 0 {
		t.Errorf("asked %q, %s", who.asked, text)
	}
}
