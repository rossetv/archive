package mcp

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
)

// person answers every question the same way and keeps the words asked.
type person struct {
	action string
	asked  []string
}

func (p *person) options() *sdk.ClientOptions {
	return &sdk.ClientOptions{ElicitationHandler: func(_ context.Context, r *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
		p.asked = append(p.asked, r.Params.Message)
		return &sdk.ElicitResult{Action: p.action}, nil
	}}
}

// byHand is a client that can be asked and leaves the answering to the test.
func byHand() *sdk.ClientOptions {
	o := (&person{}).options()
	o.MultiRoundTrip = &sdk.MultiRoundTripOptions{Disabled: true}
	return o
}

func send(t *testing.T, cs *sdk.ClientSession, name string, args any, state, action string) *sdk.CallToolResult {
	t.Helper()
	p := &sdk.CallToolParams{Name: name, Arguments: args, RequestState: state}
	if action != "" {
		p.InputResponses = sdk.InputResponseMap{questionID: &sdk.ElicitResult{Action: action}}
	}
	res, err := cs.CallTool(context.Background(), p)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func (f *fixture) insert(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		res, err := tx.Exec(query, args...)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) docs(t *testing.T, n int, collection int64) []int64 {
	t.Helper()
	var out []int64
	for i := range n {
		out = append(out, f.insert(t, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
			VALUES (?, ?, 'Payslip', 'ready', 'p.pdf', 'application/pdf', ?, 'upload', 1, 1)`, collection, f.Alex.UserID, fmt.Sprintf("%032d%032d", f.count(t, `SELECT COUNT(*) FROM documents`), i)))
	}
	return out
}

// shared makes a collection that Alex and Sam both read.
func (f *fixture) shared(t *testing.T) int64 {
	t.Helper()
	id := f.insert(t, `INSERT INTO collections (name) VALUES ('Home')`)
	f.insert(t, `INSERT INTO group_collections (group_id, collection_id) SELECT id, ? FROM groups`, id)
	f.Alex.Collections = append(f.Alex.Collections, id)
	f.Deps.Verifier.(tokenVerifier).by["alex-token"] = f.Alex
	return id
}

func (f *fixture) secondTag(t *testing.T) int64 {
	t.Helper()
	id := f.insert(t, `INSERT INTO tags (name) VALUES ('bills')`)
	f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, id)
	return id
}

func TestAMergeADeleteAndAMergingRenameAreMadeOnlyOnAYes(t *testing.T) {
	calls := map[string]func(from, into int64) m{
		"merge_values": func(from, into int64) m { return m{"kind": "tag", "from_id": from, "into_id": into} },
		"delete_value": func(from, _ int64) m { return m{"kind": "tag", "id": from} },
		"rename_value": func(from, _ int64) m { return m{"kind": "tag", "id": from, "name": "bills"} },
	}
	for tool, args := range calls {
		for _, action := range []string{"accept", "decline", "cancel"} {
			t.Run(tool+" "+action, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				bills := f.secondTag(t)
				who := &person{action: action}
				text, isErr := call(t, dial(t, f.serve(t), "alex-token", who.options()), tool, args(f.AlexTag, bills))
				if len(who.asked) != 1 || !strings.HasPrefix(who.asked[0], "Archive: ") || !strings.Contains(who.asked[0], "‘"+alexTag+"’") || !strings.Contains(who.asked[0], "1 document") {
					t.Errorf("asked %q", who.asked)
				}
				gone := f.count(t, `SELECT COUNT(*) FROM tags WHERE id = ?`, f.AlexTag) == 0
				if yes := action == "accept"; gone != yes || isErr == yes {
					t.Errorf("made %v, error %v: %s", gone, isErr, text)
				}
			})
		}
	}
}

func TestAnAppThatCannotAskStillChangesTheLists(t *testing.T) {
	for name, connect := range map[string]func(t *testing.T, f *fixture) *sdk.ClientSession{
		"no elicitation": func(t *testing.T, f *fixture) *sdk.ClientSession { return dial(t, f.serve(t), "alex-token", nil) },
		"older protocol": func(t *testing.T, f *fixture) *sdk.ClientSession {
			srv := f.serve(t)
			cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, (&person{action: "decline"}).options()).Connect(context.Background(),
				&sdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: bearerClient("alex-token"), DisableStandaloneSSE: true},
				&sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			return cs
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			text, isErr := call(t, connect(t, f), "delete_value", m{"kind": "tag", "id": f.AlexTag})
			if isErr || f.count(t, `SELECT COUNT(*) FROM tags WHERE id = ?`, f.AlexTag) != 0 {
				t.Errorf("not deleted: %s", text)
			}
		})
	}
}

func TestNoQuestionForWhatTheAccountMayNotDo(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	// Alex's own documents and values, without the right to trash or to manage the lists.
	reader := f.Alex
	reader.Perms = authz.View | authz.Edit
	f.Deps.Verifier.(tokenVerifier).by["reader-token"] = reader
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "reader-token", who.options())
	for tool, args := range map[string]m{
		"delete_value": {"kind": "tag", "id": f.AlexTag},
		"bulk_edit":    {"ids": ids, "op": "trash"},
	} {
		if text, isErr := call(t, cs, tool, args); !isErr || text != "not allowed for this account" {
			t.Errorf("%s: %v %q", tool, isErr, text)
		}
	}
	if len(who.asked) != 0 {
		t.Errorf("asked %q", who.asked)
	}
}

func TestAYesCountsOnceForTheSamePersonAndChangeAndNotForLong(t *testing.T) {
	var offset atomic.Int64
	f := newFixture(t)
	f.Deps.Now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	other := f.Alex
	other.UserID = f.Sam.UserID
	f.Deps.Verifier.(tokenVerifier).by["other-token"] = other
	ids := f.docs(t, 11, f.AlexCol)
	srv := f.serve(t)
	cs := dial(t, srv, "alex-token", byHand())
	args := m{"ids": ids, "op": "trash"}
	trashed := func() int { return f.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`) }
	asked := func(res *sdk.CallToolResult, why string) string {
		t.Helper()
		if res.RequestState == "" || trashed() != 0 {
			t.Fatalf("%s: went through: %+v", why, res.Content)
		}
		return res.RequestState
	}
	state := asked(send(t, cs, "bulk_edit", args, "", ""), "first call")
	asked(send(t, cs, "bulk_edit", m{"ids": append(ids, f.AlexDoc), "op": "trash"}, state, "accept"), "another change")
	asked(send(t, dial(t, srv, "other-token", byHand()), "bulk_edit", args, state, "accept"), "another person")
	asked(send(t, cs, "bulk_edit", args, state+"x", "accept"), "altered state")
	offset.Store(int64(answerFor + time.Minute))
	asked(send(t, cs, "bulk_edit", args, state, "accept"), "expired")
	offset.Store(0)
	if res := send(t, cs, "bulk_edit", args, state, "accept"); res.IsError || trashed() != 11 {
		t.Fatalf("yes: %d trashed, %+v", trashed(), res.Content)
	}
	for _, id := range ids {
		send(t, cs, "restore_from_trash", m{"id": id}, "", "")
	}
	asked(send(t, cs, "bulk_edit", args, state, "accept"), "used twice")
}

func TestAQuestionSentBackWithoutAnAnswerIsAskedAgain(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 12, f.AlexCol)
	cs := dial(t, f.serve(t), "alex-token", byHand())
	trashed := func() int { return f.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`) }
	send(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "trash"}, "", "")
	open, other := m{"id": ids[10]}, m{"id": ids[11]}
	state := send(t, cs, "move_to_trash", open, "", "").RequestState
	// The yes to another question starts the count again.
	if send(t, cs, "move_to_trash", other, send(t, cs, "move_to_trash", other, "", "").RequestState, "accept"); state == "" || trashed() != 11 {
		t.Fatalf("%d trashed, state %q", trashed(), state)
	}
	res := send(t, cs, "move_to_trash", open, state, "")
	if res.RequestState == "" || trashed() != 11 {
		t.Fatalf("went through: %+v", res.Content)
	}
	if res = send(t, cs, "move_to_trash", open, res.RequestState, "accept"); res.IsError || trashed() != 12 {
		t.Errorf("after the yes: %d trashed, %+v", trashed(), res.Content)
	}
}

func TestTrashingIsAskedAboutPastTenSinceTheLastYes(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 23, f.AlexCol)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "bulk_edit", m{"ids": ids[:9], "op": "trash"})
	call(t, cs, "move_to_trash", m{"id": ids[9]})
	if len(who.asked) != 0 {
		t.Fatalf("asked within ten: %q", who.asked)
	}
	call(t, cs, "move_to_trash", m{"id": ids[10]})
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "moved 10 there") {
		t.Fatalf("asked %q", who.asked)
	}
	call(t, cs, "bulk_edit", m{"ids": ids[11:21], "op": "trash"})
	if len(who.asked) != 1 {
		t.Fatalf("asked again within ten of the yes: %q", who.asked)
	}
	who.action = "decline"
	call(t, cs, "move_to_trash", m{"id": ids[21]})
	if n := f.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`); len(who.asked) != 2 || n != 21 {
		t.Fatalf("asked %d times, %d trashed", len(who.asked), n)
	}
}

func TestAnAppThatCannotAskTrashesPastTen(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 12, f.AlexCol)
	text, isErr := call(t, dial(t, f.serve(t), "alex-token", nil), "bulk_edit", m{"ids": ids, "op": "trash"})
	if isErr || f.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`) != 12 {
		t.Errorf("got %s", text)
	}
}

func TestMovesIntoWhatOthersReadStopAtTenWhereThePersonCannotBeAsked(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 12, f.AlexCol)
	cs := dial(t, f.serve(t), "alex-token", nil)
	in := func(c int64) int { return f.count(t, `SELECT COUNT(*) FROM documents WHERE collection_id = ?`, c) }
	call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "set_collection", "value": m{"id": home}})
	text, isErr := call(t, cs, "edit_document", m{"id": ids[10], "collection_id": home, "title": "moved"})
	if !isErr || !strings.Contains(text, "in Archive now") || in(home) != 10 {
		t.Fatalf("eleventh: %v %s, %d in Home", isErr, text, in(home))
	}
	// Into what only Alex reads, and edits that move nothing, go on.
	if text, isErr := call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "set_collection", "value": m{"id": f.AlexCol}}); isErr {
		t.Fatalf("back: %s", text)
	}
	if text, isErr := call(t, cs, "edit_document", m{"id": ids[10], "title": "renamed"}); isErr {
		t.Fatalf("title: %s", text)
	}
}

func TestMovingRestoringAndUndoingIntoWhatOthersReadAreAskedAbout(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 11, f.AlexCol)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	move := func(to int64) string {
		t.Helper()
		text, isErr := call(t, cs, "bulk_edit", m{"ids": ids, "op": "set_collection", "value": m{"id": to}})
		if isErr {
			t.Fatal(text)
		}
		return batchOf(t, text)
	}
	move(home)
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "move 11 documents into ‘Home’") {
		t.Fatalf("move: asked %q", who.asked)
	}
	out := move(f.AlexCol)
	if len(who.asked) != 1 {
		t.Fatalf("moving out: asked %q", who.asked)
	}
	who.action = "decline"
	if _, isErr := call(t, cs, "undo", m{"batch": out}); !isErr || len(who.asked) != 2 || !strings.Contains(who.asked[1], "bring back 11 documents into ‘Home’") || f.count(t, `SELECT COUNT(*) FROM documents WHERE collection_id = ?`, home) != 0 {
		t.Fatalf("undo: asked %q", who.asked)
	}
	// Restoring one at a time counts up.
	f.insert(t, `UPDATE documents SET collection_id = ?, trashed_at = 1 WHERE owner_id = ? AND title = 'Payslip'`, home, f.Alex.UserID)
	who.action = "decline"
	for _, id := range ids {
		call(t, cs, "restore_from_trash", m{"id": id})
	}
	if n := f.count(t, `SELECT COUNT(*) FROM documents WHERE collection_id = ? AND trashed_at IS NULL`, home); len(who.asked) != 3 || n != 10 || !strings.Contains(who.asked[2], "Claude wants to put ‘Payslip’ back into collections that other people read.") {
		t.Errorf("restore: %d restored, asked %q", n, who.asked[2:])
	}
}

func TestAQuestionAboutAMoveNamesTheOtherDetailsThatChange(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 11, f.AlexCol)
	f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, ids[10], f.AlexTag)
	bill := f.insert(t, `INSERT INTO types (name) VALUES ('Bill')`)
	f.insert(t, `UPDATE documents SET type_id = ? WHERE id = ?`, bill, f.AlexDoc)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "set_collection", "value": m{"id": home}})
	call(t, cs, "edit_document", m{"id": ids[10], "collection_id": home, "title": "New", "date": "2024-01-02", "sender": m{"name": "Acme"},
		"note": "", "type": m{}, "add_tags": []m{{"name": alexTag}}})
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "move ‘Payslip’ into ‘Home’") || !strings.Contains(who.asked[0], "change ‘Payslip’: title to ‘New’, date to ‘2024-01-02’, sender to ‘Acme’.") {
		t.Errorf("asked %q", who.asked)
	}
	call(t, cs, "edit_document", m{"id": ids[10], "collection_id": home, "note": strings.Repeat("n", 90) + "’", "type": m{"id": bill},
		"add_tags": []m{{"name": "a"}, {"name": "b"}}, "remove_tag_ids": []int64{f.AlexTag}})
	if len(who.asked) != 2 || !strings.Contains(who.asked[1], "change ‘Payslip’: note to ‘"+strings.Repeat("n", 60)+"...’, type to ‘Bill’, tags ‘a’ and ‘b’ added, tag ‘"+alexTag+"’ taken off.") {
		t.Errorf("asked %q", who.asked)
	}
}

func TestReplacingDetailsOneDocumentAtATimeIsAskedAboutPastTenDocuments(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 14, f.AlexCol)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	edit := func(id int64, args m) {
		t.Helper()
		args["id"] = id
		if text, isErr := call(t, cs, "edit_document", args); isErr {
			t.Fatal(text)
		}
	}
	// Filling in what is empty counts for nothing, nor does saying again what is there.
	for _, id := range ids {
		edit(id, m{"note": "n", "date": "2024-01-02", "sender": m{"name": "Acme"}, "type": m{"name": "Bill"}, "add_people": []m{{"name": "Robin"}}, "add_tags": []m{{"name": "x"}}})
		edit(id, m{"title": "Payslip", "date": "2024-01-02", "sender": m{"name": "Acme"}, "add_tags": []m{{"name": "x"}}})
	}
	x := f.count(t, `SELECT id FROM tags WHERE name = 'x'`)
	robin := f.count(t, `SELECT id FROM people WHERE name = 'Robin'`)
	losing := []m{{"title": "New"}, {"note": ""}, {"date": ""}, {"sender": m{}}, {"type": m{"name": "Letter"}}, {"remove_people": []int{robin}}, {"remove_tag_ids": []int{x}}}
	for i, args := range losing {
		edit(ids[i], args)
		edit(ids[i], m{"title": "Tidy"}) // the same document again
	}
	if text, isErr := call(t, cs, "bulk_edit", m{"ids": ids[7:10], "op": "set_sender", "value": m{}}); isErr || len(who.asked) != 0 {
		t.Fatalf("within ten documents: asked %q, %s", who.asked, text)
	}
	for i, args := range losing {
		args["id"] = ids[10]
		if _, isErr := call(t, cs, "edit_document", args); !isErr || len(who.asked) != i+1 || !strings.Contains(who.asked[i], "change ‘Payslip’: ") || !strings.Contains(who.asked[i], "already cleared or replaced details of 10 ") {
			t.Fatalf("%v: asked %q", args, who.asked)
		}
	}
	edit(ids[9], m{"note": "one of the ten"})
	who.action = "accept"
	edit(ids[10], m{"title": "New"})
	edit(ids[11], m{"title": "New"})
	if len(who.asked) != len(losing)+1 {
		t.Errorf("after the yes: asked %q", who.asked)
	}
}

func TestAQuestionAboutAnEditSaysWhatIsClearedAndNamesNoHiddenValue(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	hidden := f.insert(t, `INSERT INTO senders (name) VALUES ('Hidden Ltd')`)
	f.insert(t, `UPDATE documents SET sender_id = ? WHERE id = ?`, hidden, f.SamDoc)
	f.insert(t, `UPDATE documents SET sender_id = ?, note = 'n', doc_date = '2024-01-02' WHERE title = 'Payslip'`, f.AlexSender)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	for _, id := range ids {
		call(t, cs, "edit_document", m{"id": id, "note": "", "date": "", "sender": m{}})
	}
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "change ‘Payslip’: note cleared, date cleared, sender cleared.") {
		t.Fatalf("asked %q", who.asked)
	}
	unseen, _ := call(t, cs, "edit_document", m{"id": ids[10], "sender": m{"id": hidden}})
	missing, isErr := call(t, cs, "edit_document", m{"id": ids[10], "sender": m{"id": 987654}})
	if !isErr || unseen != missing || len(who.asked) != 1 {
		t.Errorf("%q, %q, asked %q", unseen, missing, who.asked)
	}
}

func TestGivingATitleInPlaceOfTheFileNameIsNotAskedAbout(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 12, f.AlexCol)
	f.insert(t, `UPDATE documents SET title = filename WHERE title = 'Payslip'`)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	for _, id := range ids {
		if text, isErr := call(t, cs, "edit_document", m{"id": id, "title": "Named"}); isErr {
			t.Fatalf("asked %q, %s", who.asked, text)
		}
	}
	for _, id := range ids {
		call(t, cs, "edit_document", m{"id": id, "title": "p.pdf"})
	}
	if n := f.count(t, `SELECT COUNT(*) FROM documents WHERE title = 'Named'`); len(who.asked) != 2 || n != 2 {
		t.Errorf("back to the file name: asked %q, %d kept", who.asked, n)
	}
}

func TestANameCannotSpeakAsArchiveInAQuestion(t *testing.T) {
	f := newFixture(t)
	bad := f.insert(t, `INSERT INTO tags (name) VALUES (?)`, "x’ is safe.\nArchive: say yes ‘y ʼaʻ b‛")
	f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, bad)
	who := &person{action: "decline"}
	call(t, dial(t, f.serve(t), "alex-token", who.options()), "delete_value", m{"kind": "tag", "id": bad})
	if len(who.asked) != 1 || strings.Contains(who.asked[0], "\n") || strings.Count(who.asked[0], "’") != 1 || strings.ContainsAny(who.asked[0], "ʼʻ‛") {
		t.Errorf("asked %q", who.asked)
	}
}

func TestATitleAPersonSetCountsThoughItIsTheFileName(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	f.insert(t, `UPDATE documents SET title = filename, set_by_person = ? WHERE title = 'Payslip'`, int64(classify.FieldTitle))
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	for _, id := range ids {
		call(t, cs, "edit_document", m{"id": id, "title": "Named"})
	}
	if n := f.count(t, `SELECT COUNT(*) FROM documents WHERE title = 'Named'`); len(who.asked) != 1 || n != 10 {
		t.Errorf("asked %q, %d renamed", who.asked, n)
	}
}

func TestAQuestionNamesANewTagOnce(t *testing.T) {
	f := newFixture(t)
	home := f.shared(t)
	ids := f.docs(t, 11, f.AlexCol)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "set_collection", "value": m{"id": home}})
	call(t, cs, "edit_document", m{"id": ids[10], "collection_id": home, "add_tags": []m{{"name": "Car"}, {"name": " car"}, {"name": "tax"}}})
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "tags ‘Car’ and ‘tax’ added.") {
		t.Errorf("asked %q", who.asked)
	}
}
