package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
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
	private := f.insert(t, `INSERT INTO collections (name) VALUES ('Mine')`)
	f.Alex.Collections = append(f.Alex.Collections, private)
	f.Deps.Verifier.(tokenVerifier).by["alex-token"] = f.Alex
	cs := dial(t, f.serve(t), "alex-token", nil)
	f.claudeDid(t, moveCap-40, "collection", 0)
	did := func(args m) {
		t.Helper()
		text, isErr := call(t, cs, "bulk_edit", args)
		if isErr {
			t.Fatal(text)
		}
		undone := batchOf(t, text)
		if text, isErr = call(t, cs, "undo", m{"batch": undone}); isErr || f.count(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND undone_at IS NOT NULL`, undone) != 40 {
			t.Fatalf("%v: %s", args["op"], text)
		}
		if n := f.count(t, `SELECT COUNT(*) FROM history WHERE field <> 'settled' AND id > (SELECT MAX(id) FROM history WHERE batch = ?)`, undone); n != 0 {
			t.Errorf("%v: %d entries for the undo", args["op"], n)
		}
	}
	did(m{"ids": ids, "op": "trash"})
	f.insert(t, `UPDATE documents SET collection_id = ? WHERE title = 'Payslip'`, f.AlexCol)
	did(m{"ids": ids, "op": "set_collection", "value": m{"id": private}})
}

func TestClaudesUndoThatSharesFollowsTheRulesOfAMove(t *testing.T) {
	old := func(t *testing.T, f *fixture, batch string) {
		f.insert(t, `UPDATE history SET at = at - 90000 WHERE batch = ?`, batch)
		f.insert(t, `UPDATE documents SET trashed_at = trashed_at - 90000 WHERE trashed_at IS NOT NULL`)
	}
	for name, c := range map[string]struct {
		op    string
		since func(t *testing.T, f *fixture, batch string)
	}{
		"moved back at once":          {"set_collection", func(*testing.T, *fixture, string) {}},
		"trashed more than a day ago": {"trash", old},
		"trashed before access was changed": {"trash", func(t *testing.T, f *fixture, _ string) {
			f.insert(t, `INSERT INTO security_log (at, kind) SELECT MAX(at), 'user_changed' FROM history`)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			home := f.shared(t)
			ids := f.docs(t, 14, home)
			cs := dial(t, f.serve(t), "alex-token", nil)
			do := func(ids []int64) string {
				t.Helper()
				args := m{"ids": ids, "op": c.op}
				if c.op != "trash" {
					args["value"] = m{"id": f.AlexCol}
				}
				text, isErr := call(t, cs, "bulk_edit", args)
				if isErr {
					t.Fatal(text)
				}
				return batchOf(t, text)
			}
			live := func() int {
				return f.count(t, `SELECT COUNT(*) FROM documents WHERE collection_id = ? AND trashed_at IS NULL`, home)
			}
			few, many := do(ids[:3]), do(ids[3:])
			c.since(t, f, few)
			c.since(t, f, many)
			if text, isErr := call(t, cs, "undo", m{"batch": many}); !isErr || !strings.Contains(text, "in Archive now") || live() != 0 {
				t.Fatalf("eleven went back: %s", text)
			}
			text, isErr := call(t, cs, "undo", m{"batch": few})
			if isErr || live() != 3 {
				t.Fatal(text)
			}
			if n := f.count(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND via_claude = 1 AND user_id = ? AND undone_at IS NULL`, batchOf(t, text), f.Alex.UserID); n != 3 {
				t.Errorf("%d entries for the undo", n)
			}
			move := m{"ids": f.docs(t, 8, f.AlexCol), "op": "set_collection", "value": m{"id": home}}
			if text, isErr := call(t, cs, "bulk_edit", move); !isErr {
				t.Errorf("the undo did not count: %s", text)
			}
			last := do(ids[:1])
			c.since(t, f, last)
			f.claudeDid(t, moveCap, "restored", 0)
			if text, isErr := call(t, cs, "undo", m{"batch": last}); !isErr || !strings.Contains(text, "no such cap") {
				t.Errorf("over the cap: %s", text)
			}
		})
	}
}

func TestClaudesUndoIntoACollectionSharedSinceFollowsTheRulesOfAMove(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	cs := dial(t, f.serve(t), "alex-token", nil)
	private := f.insert(t, `INSERT INTO collections (name) VALUES ('Mine')`)
	f.Alex.Collections = append(f.Alex.Collections, private)
	f.Deps.Verifier.(tokenVerifier).by["alex-token"] = f.Alex
	text, isErr := call(t, cs, "bulk_edit", m{"ids": ids, "op": "set_collection", "value": m{"id": private}})
	if isErr {
		t.Fatal(text)
	}
	f.insert(t, `INSERT INTO group_collections (group_id, collection_id) SELECT group_id, ? FROM group_collections WHERE collection_id = ?`, f.AlexCol, f.SamCol)
	if text, isErr := call(t, cs, "undo", m{"batch": batchOf(t, text)}); !isErr || f.count(t, `SELECT COUNT(*) FROM documents WHERE collection_id = ?`, private) != 11 {
		t.Error(text)
	}
}

func TestTakingBackTheChoiceOfAWaitingDocumentsCollectionSharesNothing(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 10, home)
	f.insert(t, `UPDATE documents SET awaiting_rules = 1 WHERE title = 'Payslip'`)
	cs := dial(t, f.serve(t), "alex-token", nil)
	text, isErr := call(t, cs, "bulk_edit", m{"ids": ids, "op": "set_collection", "value": m{"id": home}})
	if isErr {
		t.Fatal(text)
	}
	if text, isErr := call(t, cs, "undo", m{"batch": batchOf(t, text)}); isErr {
		t.Error(text)
	}
}

func TestClaudeCanTakeBackItsUndoOfABatch(t *testing.T) {
	f := newFixture(t)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	tagged := func() int {
		return f.count(t, `SELECT COUNT(*) FROM document_tags dt JOIN tags t ON t.id = dt.tag_id WHERE t.name = 'x'`)
	}
	text, isErr := call(t, cs, "undo", m{"batch": f.byHand(t, "add_tag", f.docs(t, 3, f.AlexCol), &api.SetRef{Name: "x"})})
	if isErr || tagged() != 0 {
		t.Fatal(text)
	}
	if text, isErr = call(t, cs, "undo", m{"batch": batchOf(t, text)}); isErr || tagged() != 3 || len(who.asked) != 1 {
		t.Errorf("%d tagged, asked %q: %s", tagged(), who.asked, text)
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

func TestBringingBackADocumentStillWaitingForTheRulesSharesNothing(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 22, home)
	f.insert(t, `UPDATE documents SET awaiting_rules = 1 WHERE title = 'Payslip'`)
	cs := dial(t, f.serve(t), "alex-token", nil)
	trash := func(ids []int64) string {
		t.Helper()
		text, isErr := call(t, cs, "bulk_edit", m{"ids": ids, "op": "trash"})
		if isErr {
			t.Fatal(text)
		}
		f.insert(t, `UPDATE history SET at = at - 90000 WHERE field = 'trash'`)
		f.insert(t, `UPDATE documents SET trashed_at = trashed_at - 90000 WHERE trashed_at IS NOT NULL`)
		return batchOf(t, text)
	}
	trash(ids[:11])
	for _, id := range ids[:11] {
		if text, isErr := call(t, cs, "restore_from_trash", m{"id": id}); isErr {
			t.Fatalf("restore: %s", text)
		}
	}
	if text, isErr := call(t, cs, "undo", m{"batch": trash(ids[11:])}); isErr {
		t.Errorf("undo: %s", text)
	}
}

func TestAQuestionAboutBringingBackAnEditNamesTheDetailsThatGoBack(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 11, home)
	f.insert(t, `UPDATE documents SET collection_id = ? WHERE id <> ? AND title = 'Payslip'`, f.AlexCol, ids[10])
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "set_collection", "value": m{"id": home}})
	text, isErr := call(t, cs, "edit_document", m{"id": ids[10], "collection_id": f.AlexCol, "title": "New", "note": "n"})
	if isErr || len(who.asked) != 0 {
		t.Fatalf("asked %q, %s", who.asked, text)
	}
	call(t, cs, "undo", m{"batch": batchOf(t, text)})
	renamed := "‘New’ (called ‘Payslip’" + until
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "bring back "+renamed+" into ‘Home’") || !strings.Contains(who.asked[0], "change "+renamed+": its title goes back to ‘Payslip’, its note is cleared.") {
		t.Errorf("asked %q", who.asked)
	}
}

func TestAQuestionAboutUndoingAnEditOfSeveralNamesEveryDetail(t *testing.T) {
	f := newFixture(t)
	title, note, date := "New", "n", "2024-01-02"
	for _, id := range f.docs(t, 2, f.AlexCol) {
		if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), id, api.PatchRequest{Title: &title, Note: &note, Date: &date,
			Sender: &api.SetRef{Name: "Acme"}, AddTags: []api.SetRef{{Name: "x"}}}); err != nil {
			t.Fatal(err)
		}
	}
	f.insert(t, `UPDATE history SET batch = 'several' WHERE field IN ('title', 'note', 'date', 'sender', 'tags')`)
	who := &person{action: "decline"}
	call(t, dial(t, f.serve(t), "alex-token", who.options()), "undo", m{"batch": "several"})
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "they get back their earlier title, note, date, sender and tags.") {
		t.Errorf("asked %q", who.asked)
	}
}

// An undo of a list takes off what the entry gave and puts back what it took off,
// so the question words that list and not the one the entry replaced.
func TestAnUndoQuestionNamesThePeopleTheDocumentWillHave(t *testing.T) {
	ctx := context.Background()
	robin := func(map[string]int64) api.PatchRequest {
		return api.PatchRequest{People: &[]api.SetRef{{Name: "Robin Example"}}}
	}
	// personEdit makes the edit and returns the id of its history entry.
	personEdit := func(t *testing.T, f *fixture, r api.PatchRequest) (entry int64) {
		t.Helper()
		if _, err := f.Deps.Store.Edit(ctx, byPerson(f.Alex), f.AlexDoc, r); err != nil {
			t.Fatal(err)
		}
		if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = 'person'`).Scan(&entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	for name, c := range map[string]struct {
		has []string
		// deleted is deleted in Settings before the edit, and the deletion undone after it.
		deleted string
		edit    func(ids map[string]int64) api.PatchRequest
		since   func(t *testing.T, f *fixture, ids map[string]int64)
		want    []string // none: the people are cleared
	}{
		"nothing since": {[]string{"Alex Example"}, "", robin, nil, []string{"Alex Example"}},
		"to nobody":     {nil, "", robin, nil, nil},
		"one merged away since": {[]string{"Alex Example", "Kim Example"}, "", func(ids map[string]int64) api.PatchRequest {
			return api.PatchRequest{RemovePeople: []int64{ids["Alex Example"]}}
		}, func(t *testing.T, f *fixture, ids map[string]int64) {
			other := f.docs(t, 1, f.AlexCol)[0]
			pat := f.named(t, other, "Pat Example")[0]
			f.insert(t, `INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`, other, ids["Alex Example"])
			if err := f.Deps.Taxonomy.Merge(ctx, byPerson(f.Alex), taxonomy.Person, ids["Alex Example"], pat); err != nil {
				t.Fatal(err)
			}
		}, []string{"Kim Example", "Pat Example"}},
		"two merged into one since": {[]string{"Alex Example", "Kim Example"}, "", robin, func(t *testing.T, f *fixture, ids map[string]int64) {
			other := f.docs(t, 1, f.AlexCol)[0]
			for _, id := range ids {
				f.insert(t, `INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`, other, id)
			}
			if err := f.Deps.Taxonomy.Merge(ctx, byPerson(f.Alex), taxonomy.Person, ids["Alex Example"], ids["Kim Example"]); err != nil {
				t.Fatal(err)
			}
		}, []string{"Kim Example"}},
		"one put back in Settings since": {[]string{"Alex Example", "Sam Example"}, "Sam Example", robin, nil, []string{"Alex Example", "Sam Example"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ids := map[string]int64{}
			for i, id := range f.named(t, f.AlexDoc, c.has...) {
				ids[c.has[i]] = id
			}
			var batch string
			if c.deleted != "" {
				if err := f.Deps.Taxonomy.Delete(ctx, byPerson(f.Alex), taxonomy.Person, ids[c.deleted]); err != nil {
					t.Fatal(err)
				}
				if err := f.DB.R.QueryRow(`SELECT batch FROM value_changes WHERE action = 'delete'`).Scan(&batch); err != nil {
					t.Fatal(err)
				}
			}
			entry := personEdit(t, f, c.edit(ids))
			if c.since != nil {
				c.since(t, f, ids)
			}
			if batch != "" {
				if _, err := f.Deps.Taxonomy.Undo(ctx, byPerson(f.Alex), batch); err != nil {
					t.Fatal(err)
				}
			}
			_, asks := f.refusing(t)
			words := asks("undo", m{"history_id": entry})
			if len(c.want) == 0 {
				if !strings.Contains(words, "its people are cleared.") {
					t.Errorf("asked %q", words)
				}
				return
			}
			_, back, _ := strings.Cut(words, "its people go back to ")
			for _, who := range c.want {
				if !strings.Contains(back, who) {
					t.Errorf("asked %q, without %q", words, who)
				}
			}
			if got := strings.Count(back, " Example"); got != len(c.want) {
				t.Errorf("asked %q, want %d people", words, len(c.want))
			}
			// What was asked about is what the undo then does.
			if _, err := f.Deps.Store.Undo(ctx, byPerson(f.Alex), entry); err != nil {
				t.Fatal(err)
			}
			if got := f.namedOn(t, f.AlexDoc); got != strings.Join(c.want, ", ") {
				t.Errorf("the undo left %q, want %q", got, c.want)
			}
		})
	}
}

// An answer that left the people as they were changes no name, only who may.
func TestAnUndoQuestionAboutAnAnswerSaysThePeopleStayAsTheyAre(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.named(t, f.AlexDoc, "Alex Example", "Sam Example")
	f.insert(t, `UPDATE documents SET status = 'needs_look', step = 'retry', doubt = 1, reason = 'unsure' WHERE id = ?`, f.AlexDoc)
	people := []string{"Alex Example", "Sam Example"}
	if _, err := f.Deps.Store.Edit(ctx, byPerson(f.Alex), f.AlexDoc, api.PatchRequest{Confirm: true, Seen: &api.Seen{People: &people},
		People: &[]api.SetRef{{Name: people[0]}, {Name: people[1]}}}); err != nil {
		t.Fatal(err)
	}
	last := func() (entry int64) {
		t.Helper()
		if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = 'person'`).Scan(&entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	_, asks := f.refusing(t)
	if got := asks("undo", m{"history_id": last()}); !strings.Contains(got, ": its people stay as they are, and the AI may name them again.") {
		t.Errorf("asked %q", got)
	}
	// Claude took it back for someone else: undoing that gives the answer again.
	other := byPerson(f.Sam)
	other.ViaClaude, other.Collections = true, f.Alex.Collections
	if _, _, err := f.Deps.Store.UndoAsOne(ctx, other, last()); err != nil {
		t.Fatal(err)
	}
	if got := asks("undo", m{"history_id": last()}); !strings.Contains(got, ": its people stay as they are, and the AI may not change them.") {
		t.Errorf("asked %q", got)
	}
}

func TestUndoingAReprocessingIsRefusedBeforeAnyQuestion(t *testing.T) {
	f := newFixture(t)
	batch := f.byHand(t, "add_tag", []int64{f.AlexDoc}, &api.SetRef{Name: "Receipts"})
	// As a reprocessing writes: under its batch, by no one.
	for q, args := range map[string][]any{
		`UPDATE history SET user_id = NULL WHERE batch = ?`: {batch},
		`INSERT INTO reprocess_runs (batch, way, name, scope, rate, state, started_at) VALUES (?, 'redo', 'Instructions', '[]', 'half', 'ended', 1)`: {batch},
	} {
		if _, err := f.DB.W.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	if text, isErr := call(t, cs, "undo", m{"batch": batch}); !isErr || !strings.Contains(text, "as a whole") || len(who.asked) != 0 {
		t.Errorf("%v %q, asked %q", isErr, text, who.asked)
	}
}
