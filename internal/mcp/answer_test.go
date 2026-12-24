package mcp

import (
	"strings"
	"testing"
)

func TestANoIsKeptWhenTheChangeNoLongerNeedsAQuestion(t *testing.T) {
	for _, action := range []string{"decline", "cancel"} {
		t.Run("trash "+action, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ids := f.docs(t, 14, f.AlexCol)
			cs := dial(t, f.serve(t), "alex-token", byHand())
			many, few := m{"ids": ids[:11], "op": "trash"}, m{"ids": ids[11:], "op": "trash"}
			call(t, cs, "bulk_edit", m{"ids": f.docs(t, 9, f.AlexCol), "op": "trash"})
			first := send(t, cs, "bulk_edit", many, "", "").RequestState
			second := send(t, cs, "bulk_edit", few, "", "").RequestState
			if first == "" || second == "" {
				t.Fatal("not asked about both")
			}
			send(t, cs, "bulk_edit", many, first, "accept")
			res := send(t, cs, "bulk_edit", few, second, action)
			if n := f.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`); !res.IsError || n != 20 {
				t.Errorf("refused %v, %d in the Trash", res.IsError, n)
			}
		})
		t.Run("rename "+action, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			bills := f.secondTag(t)
			cs := dial(t, f.serve(t), "alex-token", byHand())
			args := m{"kind": "tag", "id": f.AlexTag, "name": "bills"}
			state := send(t, cs, "rename_value", args, "", "").RequestState
			f.insert(t, `DELETE FROM tags WHERE id = ?`, bills)
			res := send(t, cs, "rename_value", args, state, action)
			if n := f.count(t, `SELECT COUNT(*) FROM tags WHERE name = ?`, alexTag); state == "" || !res.IsError || n != 1 {
				t.Errorf("asked %v, refused %v, %d with the old name", state != "", res.IsError, n)
			}
		})
	}
}

func TestAQuestionAnsweredNoCannotBeAnsweredYesLater(t *testing.T) {
	f := newFixture(t)
	args := m{"ids": f.docs(t, 11, f.AlexCol), "op": "trash"}
	cs := dial(t, f.serve(t), "alex-token", byHand())
	state := send(t, cs, "bulk_edit", args, "", "").RequestState
	send(t, cs, "bulk_edit", args, state, "decline")
	if res := send(t, cs, "bulk_edit", args, state, "accept"); state == "" || res.RequestState == "" {
		t.Errorf("made on the old question: %+v", res.Content)
	}
}

func TestTwoQuestionsAskedAtOnceEachTakeTheirOwnYes(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 22, f.AlexCol)
	cs := dial(t, f.serve(t), "alex-token", byHand())
	calls := []m{{"ids": ids[:11], "op": "trash"}, {"ids": ids[11:], "op": "trash"}}
	call(t, cs, "bulk_edit", m{"ids": f.docs(t, 5, f.AlexCol), "op": "trash"})
	var states []string
	for _, args := range calls {
		states = append(states, send(t, cs, "bulk_edit", args, "", "").RequestState)
	}
	for i, args := range calls {
		if res := send(t, cs, "bulk_edit", args, states[i], "accept"); res.IsError || res.RequestState != "" {
			t.Errorf("yes %d asked again: %+v", i+1, res.Content)
		}
	}
	if n := f.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`); n != 27 {
		t.Errorf("%d in the Trash", n)
	}
}

func TestAYesIsForTheDocumentsItNamed(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 12, f.AlexCol)
	f.insert(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, ids[11])
	cs := dial(t, f.serve(t), "alex-token", byHand())
	args := m{"ids": ids, "op": "trash"}
	state := send(t, cs, "bulk_edit", args, "", "").RequestState
	f.insert(t, `UPDATE documents SET trashed_at = NULL WHERE id = ?`, ids[11])
	if res := send(t, cs, "bulk_edit", args, state, "accept"); res.RequestState == "" {
		t.Errorf("another document went with the yes: %+v", res.Content)
	}
}

func TestAYesIsForTheValuesItReplaces(t *testing.T) {
	for name, c := range map[string]struct {
		tool  string
		args  m
		since string // what a person changes before the yes
	}{
		"a title":                {"edit_document", m{"title": "Claude's"}, `UPDATE documents SET title = 'Mine' WHERE id = ?`},
		"a note":                 {"edit_document", m{"note": "Claude's"}, `UPDATE documents SET note = 'mine' WHERE id = ?`},
		"a sender":               {"edit_document", m{"sender": m{"name": "third"}}, `UPDATE documents SET sender_id = 901 WHERE id = ?`},
		"a collection":           {"edit_document", m{"collection_id": 900, "note": ""}, `UPDATE documents SET collection_id = 901 WHERE id = ?`},
		"a sender in bulk":       {"bulk_edit", m{"op": "set_sender", "value": m{"name": "third"}}, `UPDATE documents SET sender_id = 901 WHERE id = ?`},
		"a collection in bulk":   {"bulk_edit", m{"op": "set_collection", "value": m{"id": 900}}, `UPDATE documents SET collection_id = 901 WHERE id = ?`},
		"the name of a document": {"move_to_trash", m{}, `UPDATE documents SET title = 'Mine' WHERE id = ?`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			for _, id := range []int64{900, 901} {
				f.insert(t, `INSERT INTO senders (id, name) VALUES (?, ?)`, id, "s"+itoa(id))
				f.insert(t, `INSERT INTO collections (id, name) VALUES (?, ?)`, id, "c"+itoa(id))
				f.Alex.Collections = append(f.Alex.Collections, id)
			}
			f.insert(t, `INSERT INTO group_collections (group_id, collection_id) SELECT id, 900 FROM groups`)
			f.Deps.Verifier.(tokenVerifier).by["alex-token"] = f.Alex
			ids := f.docs(t, 31, f.AlexCol)
			f.insert(t, `UPDATE documents SET sender_id = 900, note = 'n' WHERE title = 'Payslip'`)
			cs := dial(t, f.serve(t), "alex-token", byHand())
			// Ten of each kind first, so that the next one is asked about.
			call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "trash"})
			call(t, cs, "bulk_edit", m{"ids": ids[10:20], "op": "set_sender", "value": m{}})
			call(t, cs, "bulk_edit", m{"ids": ids[20:30], "op": "set_collection", "value": m{"id": 900}})
			c.args["id"] = ids[30]
			if c.tool == "bulk_edit" {
				delete(c.args, "id")
				c.args["ids"] = ids[30:]
			}
			state := send(t, cs, c.tool, c.args, "", "").RequestState
			f.insert(t, c.since, ids[30])
			res := send(t, cs, c.tool, c.args, state, "accept")
			if state == "" || res.RequestState == "" {
				t.Fatalf("asked %v, made on a yes to another value: %+v", state != "", res.Content)
			}
			if res = send(t, cs, c.tool, c.args, res.RequestState, "accept"); res.IsError || res.RequestState != "" {
				t.Errorf("the second yes: %+v", res.Content)
			}
		})
	}
}

func TestTheQuestionNamesTheDocumentsAndCountsOnlyWhatWentBefore(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 12, f.AlexCol)
	for i, title := range []string{"Lease", "Deed", "Will"} {
		f.insert(t, `UPDATE documents SET title = ? WHERE id = ?`, title, ids[i])
	}
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "bulk_edit", m{"ids": ids[:11], "op": "trash"})
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "11 documents to the Trash: ‘Lease’, ‘Deed’, ‘Will’ and 8 more.") || strings.Contains(who.asked[0], "moved 0") || strings.Contains(who.asked[0], "last day") {
		t.Fatalf("asked %q", who.asked)
	}
	call(t, cs, "bulk_edit", m{"ids": ids[2:], "op": "trash"})
	call(t, cs, "move_to_trash", m{"id": ids[0]})
	if q := who.asked[len(who.asked)-1]; !strings.Contains(q, "move ‘Lease’ to the Trash") || !strings.Contains(q, "moved 10 there") {
		t.Errorf("asked %q", q)
	}
}

func TestADocumentTheRulesHaveNotFiledCountsAsMovedWhenItsCollectionIsChosen(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 12, home)
	f.insert(t, `UPDATE documents SET awaiting_rules = 1 WHERE owner_id = ? AND title = 'Payslip'`, f.Alex.UserID)
	cs := dial(t, f.serve(t), "alex-token", nil)
	args := m{"ids": ids[:11], "op": "set_collection", "value": m{"id": home}}
	if text, isErr := call(t, cs, "bulk_edit", args); !isErr {
		t.Fatalf("eleven at once: %s", text)
	}
	args["ids"] = ids[:10]
	if text, isErr := call(t, cs, "bulk_edit", args); isErr {
		t.Fatal(text)
	}
	if text, isErr := call(t, cs, "edit_document", m{"id": ids[10], "collection_id": home}); !isErr || f.count(t, `SELECT awaiting_rules FROM documents WHERE id = ?`, ids[10]) != 1 {
		t.Errorf("the eleventh: %s", text)
	}
}

func TestReplacingOrClearingDetailsOnManyDocumentsIsAskedAbout(t *testing.T) {
	for name, c := range map[string]struct {
		give string // puts the detail on every document
		args m
		says string
	}{
		"tag taken off":    {`INSERT INTO document_tags (document_id, tag_id) SELECT id, 900 FROM documents WHERE title = 'Payslip'`, m{"op": "remove_tag", "value": m{"name": "keep"}}, "take the tag ‘keep’ off 11 documents"},
		"sender cleared":   {`UPDATE documents SET sender_id = 900 WHERE title = 'Payslip'`, m{"op": "set_sender", "value": m{}}, "clear the sender of 11 documents"},
		"type replaced":    {`UPDATE documents SET type_id = 900 WHERE title = 'Payslip'`, m{"op": "set_type", "value": m{"name": "other"}}, "change the type of 11 documents to ‘other’"},
		"person taken off": {`INSERT OR IGNORE INTO document_people SELECT id, 900 FROM documents WHERE title = 'Payslip'`, m{"op": "remove_people", "value": m{"name": "keep"}}, "take the person ‘keep’ off 11 documents"},
		"one of two people taken off": {`INSERT INTO people (id, name) VALUES (901, 'beside'); INSERT OR IGNORE INTO document_people SELECT id, 900 FROM documents WHERE title = 'Payslip'; INSERT INTO document_people SELECT id, 901 FROM documents WHERE title = 'Payslip'`,
			m{"op": "remove_people", "value": m{"name": "beside"}}, "take the person ‘beside’ off 11 documents"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			for _, table := range []string{"senders", "types", "people", "tags"} {
				f.insert(t, `INSERT INTO `+table+` (id, name) VALUES (900, 'keep')`)
			}
			c.args["ids"] = f.docs(t, 11, f.AlexCol)
			who := &person{action: "decline"}
			srv := f.serve(t)
			cs := dial(t, srv, "alex-token", who.options())
			fill := m{"ids": c.args["ids"], "op": c.args["op"], "value": m{"name": "keep"}}
			if text, isErr := call(t, cs, "bulk_edit", fill); len(who.asked) != 0 {
				t.Fatalf("asked with nothing there to lose: %q, %v %s", who.asked, isErr, text)
			}
			f.insert(t, c.give)
			if _, isErr := call(t, cs, "bulk_edit", c.args); !isErr || len(who.asked) != 1 || !strings.Contains(who.asked[0], c.says) {
				t.Fatalf("asked %q", who.asked)
			}
			if text, isErr := call(t, dial(t, srv, "alex-token", nil), "bulk_edit", c.args); isErr {
				t.Errorf("an app that cannot ask: %s", text)
			}
		})
	}
}

func TestAQuestionAboutAValueNobodyMaySeeIsNotAsked(t *testing.T) {
	f := newFixture(t)
	hidden := f.insert(t, `INSERT INTO senders (name) VALUES ('Hidden Ltd')`)
	f.insert(t, `UPDATE documents SET sender_id = ? WHERE id = ?`, hidden, f.SamDoc)
	ids := f.docs(t, 11, f.AlexCol)
	f.insert(t, `UPDATE documents SET sender_id = ? WHERE title = 'Payslip'`, f.AlexSender)
	who := &person{action: "accept"}
	text, isErr := call(t, dial(t, f.serve(t), "alex-token", who.options()), "bulk_edit", m{"ids": ids, "op": "set_sender", "value": m{"id": hidden}})
	if !isErr || len(who.asked) != 0 {
		t.Errorf("asked %q, %s", who.asked, text)
	}
}
