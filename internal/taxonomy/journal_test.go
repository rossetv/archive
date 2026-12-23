package taxonomy_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func run(t *testing.T, d *db.DB, query string) {
	t.Helper()
	if _, err := d.W.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// docs lists every document as "id:sender:tags".
func docs(t *testing.T, d *db.DB) string {
	t.Helper()
	var s string
	if err := d.R.QueryRow(`SELECT group_concat(line, ' ') FROM (SELECT d.id || ':' || COALESCE(x.name, '') || ':' ||
		COALESCE((SELECT group_concat(name, ',') FROM (SELECT g.name FROM document_tags dt JOIN tags g ON g.id = dt.tag_id WHERE dt.document_id = d.id ORDER BY g.name)), '') AS line
		FROM documents d LEFT JOIN senders x ON x.id = d.sender_id ORDER BY d.id)`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// last returns the batch of the newest change.
func last(t *testing.T, s *taxonomy.Service) string {
	t.Helper()
	got, err := s.Changes(ctx, admin, false, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("changes: %v %v", got, err)
	}
	return got[0].Batch
}

func undo(t *testing.T, s *taxonomy.Service, p authz.Principal, batch string) taxonomy.Undone {
	t.Helper()
	got, err := s.Undo(ctx, p, batch)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func want(t *testing.T, d *db.DB, w string) {
	t.Helper()
	if got := docs(t, d); got != w {
		t.Errorf("documents:\n got %s\nwant %s", got, w)
	}
}

func counted(t *testing.T, got taxonomy.Undone, restored, skipped, outOfReach int) {
	t.Helper()
	if got.Restored != restored || got.Skipped != skipped || got.OutOfReach != outOfReach {
		t.Errorf("restored, skipped, out of reach = %d, %d, %d; want %d, %d, %d",
			got.Restored, got.Skipped, got.OutOfReach, restored, skipped, outOfReach)
	}
}

func merge(t *testing.T, s *taxonomy.Service, kind string, from, into int64) string {
	t.Helper()
	if err := s.Merge(ctx, admin, kind, from, into); err != nil {
		t.Fatal(err)
	}
	return last(t, s)
}

func rename(t *testing.T, s *taxonomy.Service, kind string, id int64, name string) string {
	t.Helper()
	if _, _, err := s.Rename(ctx, admin, kind, id, name); err != nil {
		t.Fatal(err)
	}
	return last(t, s)
}

func remove(t *testing.T, s *taxonomy.Service, kind string, id int64) string {
	t.Helper()
	if err := s.Delete(ctx, admin, kind, id); err != nil {
		t.Fatal(err)
	}
	return last(t, s)
}

func TestUndoingAMergeSparesDocumentsChangedSinceAndCountsThePurged(t *testing.T) {
	s, d := setup(t)
	batch := merge(t, s, taxonomy.Sender, 1, 2)
	run(t, d, `UPDATE documents SET sender_id = 3 WHERE id = 1; DELETE FROM documents WHERE id = 2`)
	counted(t, undo(t, s, admin, batch), 1, 2, 0)
	want(t, d, "1:Unused:bills 3:Acme: 4:Zed:bills")

	// A second go changes nothing, even once the skipped document holds the target again.
	run(t, d, `UPDATE documents SET sender_id = 2 WHERE id = 1`)
	if got := undo(t, s, admin, batch); !got.AlreadyUndone {
		t.Errorf("second undo: %+v", got)
	}
	want(t, d, "1:Zed:bills 3:Acme: 4:Zed:bills")
}

func TestUndoingADeleteFillsOnlyDocumentsStillWithoutOne(t *testing.T) {
	s, d := setup(t)
	batch := remove(t, s, taxonomy.Sender, 1)
	run(t, d, `UPDATE documents SET sender_id = 2 WHERE id = 2`)
	counted(t, undo(t, s, admin, batch), 2, 1, 0)
	want(t, d, "1:Acme:bills 2:Zed:bills,tax 3:Acme: 4:Zed:bills")
}

func TestUndoingTheDeleteOfAnUnusedValueMakesItAgain(t *testing.T) {
	s, d := setup(t)
	undo(t, s, admin, remove(t, s, taxonomy.Sender, 3))
	var name string
	if err := d.R.QueryRow(`SELECT name FROM senders WHERE id = 3`).Scan(&name); err != nil || name != "Unused" {
		t.Errorf("sender 3 = %q, %v", name, err)
	}
}

func TestUndoingATagChangeGivesBackExactlyTheTagsEachHad(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *taxonomy.Service) string{
		"merge":  func(t *testing.T, s *taxonomy.Service) string { return merge(t, s, taxonomy.Tag, 1, 2) },
		"delete": func(t *testing.T, s *taxonomy.Service) string { return remove(t, s, taxonomy.Tag, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			run(t, d, `INSERT INTO document_tags VALUES (3, 2)`)
			before := docs(t, d)
			counted(t, undo(t, s, admin, change(t, s)), 3, 0, 0)
			want(t, d, before)
		})
	}
}

func TestUndoRefusesWhileALaterChangeStandsInTheWay(t *testing.T) {
	s, d := setup(t)
	before := docs(t, d)
	first := merge(t, s, taxonomy.Sender, 1, 2)
	second := rename(t, s, taxonomy.Sender, 2, "Zed Ltd")
	third := merge(t, s, taxonomy.Sender, 2, 3)
	after := docs(t, d)
	var blocked *taxonomy.LaterChangeError
	if _, err := s.Undo(ctx, admin, first); !errors.As(err, &blocked) || blocked.Later.Batch != third {
		t.Fatalf("err = %v %+v", err, blocked)
	}
	want(t, d, after)
	undo(t, s, admin, third)
	undo(t, s, admin, second)
	undo(t, s, admin, first)
	want(t, d, before)
}

func TestUndoingARenameNeverMergesIntoAValueHoldingTheOldName(t *testing.T) {
	s, d := setup(t)
	batch := rename(t, s, taxonomy.Sender, 1, "Acme Ltd")
	run(t, d, `INSERT INTO senders (id, name) VALUES (9, 'acme')`)
	before := docs(t, d)
	var taken *taxonomy.NameTakenError
	if _, err := s.Undo(ctx, admin, batch); !errors.As(err, &taken) || taken.Name != "Acme" {
		t.Fatalf("err = %v", err)
	}
	want(t, d, before)
}

func TestUndoingARenameBringsTheNameAndTheSearchIndexBack(t *testing.T) {
	s, d := setup(t)
	s.Reindex = store.Reindex
	batch := rename(t, s, taxonomy.Sender, 1, "Globex")
	counted(t, undo(t, s, admin, batch), 3, 0, 0)
	want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
	for word, want := range map[string]int{"Acme": 3, "Globex": 0} {
		var n int
		if err := d.R.QueryRow(`SELECT COUNT(*) FROM fts WHERE fts MATCH ?`, "sender:"+word).Scan(&n); err != nil || n != want {
			t.Errorf("search for %s finds %d, %v; want %d", word, n, err, want)
		}
	}
}

func TestUndoMakesTheValueAgainByNameWhenItsIDIsTaken(t *testing.T) {
	s, d := setup(t)
	run(t, d, `UPDATE documents SET sender_id = 3 WHERE id = 1`)
	batch := remove(t, s, taxonomy.Sender, 3)
	run(t, d, `INSERT INTO senders (id, name) VALUES (3, 'Initech'); UPDATE documents SET sender_id = 3 WHERE id = 2`)
	undo(t, s, admin, batch)
	want(t, d, "1:Unused:bills 2:Initech:bills,tax 3:Acme: 4:Zed:bills")
}

func TestUndoReusesAValueOfTheSameNameMadeSince(t *testing.T) {
	s, d := setup(t)
	batch := remove(t, s, taxonomy.Sender, 2)
	run(t, d, `INSERT INTO senders (id, name) VALUES (9, 'zed')`)
	undo(t, s, admin, batch)
	want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:zed:bills")
}

// Each case edits document 1, changes the list, undoes the change and then
// undoes the edit: the history must lead back to the value by its own name.
func TestHistoryNamesTheRightValueAfterAChangeAndItsUndo(t *testing.T) {
	toZed := api.PatchRequest{Sender: &api.SetRef{ID: 2}}
	for name, c := range map[string]func(*testing.T, *taxonomy.Service, *db.DB){
		"merge": func(t *testing.T, s *taxonomy.Service, d *db.DB) {
			undo(t, s, admin, merge(t, s, taxonomy.Sender, 1, 3))
		},
		"merge, the id taken since": func(t *testing.T, s *taxonomy.Service, d *db.DB) {
			batch := merge(t, s, taxonomy.Sender, 1, 3)
			run(t, d, `INSERT INTO senders (id, name) VALUES (1, 'Initech')`)
			undo(t, s, admin, batch)
		},
		"rename": func(t *testing.T, s *taxonomy.Service, d *db.DB) {
			undo(t, s, admin, rename(t, s, taxonomy.Sender, 1, "Acme Ltd"))
		},
		"two merges, both undone": func(t *testing.T, s *taxonomy.Service, d *db.DB) {
			first := merge(t, s, taxonomy.Sender, 1, 3)
			second := merge(t, s, taxonomy.Sender, 3, 2)
			run(t, d, `INSERT INTO senders (id, name) VALUES (3, 'Initech')`)
			undo(t, s, admin, second)
			undo(t, s, admin, first)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			id := edit(t, d, toZed)
			c(t, s, d)
			if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
				t.Fatal(err)
			}
			if got := values(t, d); got != "Acme/bills" {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestUndoingOneOfTwoMergesLeavesHistoryPointingAtTheValueMadeAgain(t *testing.T) {
	s, d := setup(t)
	id := edit(t, d, api.PatchRequest{Sender: &api.SetRef{ID: 2}})
	merge(t, s, taxonomy.Sender, 1, 3)
	second := merge(t, s, taxonomy.Sender, 3, 2)
	run(t, d, `INSERT INTO senders (id, name) VALUES (3, 'Initech')`)
	undo(t, s, admin, second)
	if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
		t.Fatal(err)
	}
	if got := values(t, d); got != "Unused/bills" {
		t.Errorf("got %q", got)
	}
}

func TestUndoingAnEditMadeAfterARenameThatWasUndoneUsesTheOldName(t *testing.T) {
	s, d := setup(t)
	batch := rename(t, s, taxonomy.Sender, 1, "Acme Ltd")
	id := edit(t, d, api.PatchRequest{Sender: &api.SetRef{ID: 2}})
	undo(t, s, admin, batch)
	if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
		t.Fatal(err)
	}
	if got := values(t, d); got != "Acme/bills" {
		t.Errorf("got %q", got)
	}
}

func TestUndoMarksTheDocumentsHistoryEntryUndone(t *testing.T) {
	s, d := setup(t)
	batch := merge(t, s, taxonomy.Sender, 1, 2)
	undo(t, s, admin, batch)
	var pending int
	if err := d.R.QueryRow(`SELECT COUNT(*) FROM history WHERE batch = ? AND undone_at IS NULL`, batch).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	var all int
	if err := d.R.QueryRow(`SELECT COUNT(*) FROM history WHERE batch = ?`, batch).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if pending != 0 || all != 3 {
		t.Errorf("entries = %d, not undone = %d", all, pending)
	}
}

func TestUndoNeedsTheRightAndTouchesOnlyDocumentsInReach(t *testing.T) {
	s, d := setup(t)
	batch := merge(t, s, taxonomy.Sender, 1, 2)
	after := docs(t, d)
	viewer := authz.Principal{UserID: 1, Perms: authz.View, AllCollections: true}
	if _, err := s.Undo(ctx, viewer, batch); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Errorf("without the right: %v", err)
	}
	stranger := authz.Principal{UserID: 7, Perms: authz.View | authz.ManageSettings}
	if _, err := s.Undo(ctx, stranger, batch); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("reaching nothing: %v", err)
	}
	want(t, d, after)

	// Sam made document 3 and is limited to Home: only document 1 and 3 are his.
	sam := authz.Principal{UserID: 2, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}
	counted(t, undo(t, s, sam, batch), 2, 0, 1)
	want(t, d, "1:Acme:bills 2:Zed:bills,tax 3:Acme: 4:Zed:bills")
	got, err := s.Changes(ctx, admin, false, 0)
	if err != nil || got[len(got)-1].Undone {
		t.Errorf("a partly undone change reads as undone: %+v %v", got, err)
	}
	counted(t, undo(t, s, admin, batch), 1, 0, 0)
	want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
}

func TestEveryChangeAndUndoIsRecordedAndCounted(t *testing.T) {
	s, _ := setup(t)
	at := time.Unix(5000, 0)
	s.Now = func() time.Time { return at }
	claude := admin
	claude.ViaClaude = true
	rename(t, s, taxonomy.Tag, 2, "duty")
	if err := s.Delete(ctx, claude, taxonomy.Sender, 1); err != nil {
		t.Fatal(err)
	}
	batch := last(t, s)
	undo(t, s, claude, batch)

	got, err := s.Changes(ctx, admin, true, 0)
	if err != nil || len(got) != 2 {
		t.Fatalf("by Claude: %+v %v", got, err)
	}
	deleted := taxonomy.Change{Batch: batch, At: at, UserID: 1, Who: "alex@example.com", ViaClaude: true,
		Kind: "sender", Action: "delete", OldName: "Acme", Documents: 3, Undone: true}
	if got[0].Action != "undo" || got[1] != deleted {
		t.Errorf("changes: %+v", got)
	}
	if _, err := s.Undo(ctx, admin, got[0].Batch); !errors.Is(err, taxonomy.ErrNotUndoable) {
		t.Errorf("undoing an undo: %v", err)
	}
	if n, err := s.CountByClaude(ctx, 1, at); err != nil || n != 2 {
		t.Errorf("count = %d, %v", n, err)
	}
	if n, err := s.CountByClaude(ctx, 1, at.Add(time.Second)); err != nil || n != 0 {
		t.Errorf("count after = %d, %v", n, err)
	}
	other := authz.Principal{UserID: 2, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}
	if seen, err := s.Changes(ctx, other, false, 0); err != nil || len(seen) != 0 {
		t.Errorf("someone with partial sight sees %+v %v", seen, err)
	}
}

func TestARenameThatMergesIsRecordedAsAMerge(t *testing.T) {
	s, d := setup(t)
	before := docs(t, d)
	batch := rename(t, s, taxonomy.Sender, 1, "zed")
	got, _ := s.Changes(ctx, admin, false, 1)
	if got[0].Action != "merge" || got[0].NewName != "Zed" {
		t.Fatalf("%+v", got[0])
	}
	undo(t, s, admin, batch)
	want(t, d, before)
}

func TestUndoingARenameWaitsForALaterMergeIntoTheRenamedValue(t *testing.T) {
	for kind, c := range map[string]struct{ renamed, merged int64 }{
		taxonomy.Sender: {2, 1},
		taxonomy.Tag:    {2, 1},
	} {
		t.Run(kind, func(t *testing.T) {
			s, d := setup(t)
			before := docs(t, d)
			first := rename(t, s, kind, c.renamed, "Renamed")
			second := merge(t, s, kind, c.merged, c.renamed)
			var blocked *taxonomy.LaterChangeError
			if _, err := s.Undo(ctx, admin, first); !errors.As(err, &blocked) || blocked.Later.Batch != second {
				t.Fatalf("err = %v %+v", err, blocked)
			}
			undo(t, s, admin, second)
			undo(t, s, admin, first)
			want(t, d, before)
		})
	}
}

func TestUndoRefusesAMergeWhoseTargetCannotBeFound(t *testing.T) {
	s, d := setup(t)
	before := docs(t, d)
	batch := merge(t, s, taxonomy.Sender, 1, 2)
	run(t, d, `UPDATE senders SET name = 'Elsewhere' WHERE id = 2`)
	if _, err := s.Undo(ctx, admin, batch); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	run(t, d, `UPDATE senders SET name = 'Zed' WHERE id = 2`)
	counted(t, undo(t, s, admin, batch), 3, 0, 0)
	want(t, d, before)
}

// threeTagsIntoOne merges three tags, all on document 2, into a fourth.
func threeTagsIntoOne(t *testing.T) (*taxonomy.Service, *db.DB, []string) {
	t.Helper()
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'invoices'), (4, 'misc');
		INSERT INTO document_tags VALUES (2, 4), (3, 2)`)
	return s, d, []string{merge(t, s, taxonomy.Tag, 1, 3), merge(t, s, taxonomy.Tag, 2, 3), merge(t, s, taxonomy.Tag, 4, 3)}
}

func TestUndoingOneMergeKeepsTheTagALaterMergeAlsoGave(t *testing.T) {
	s, d, batches := threeTagsIntoOne(t)
	undo(t, s, admin, batches[0])
	want(t, d, "1:Acme:bills 2:Acme:bills,invoices 3:Acme:invoices 4:Zed:bills")
}

func TestUndoingEveryMergeIntoATagInAnyOrderGivesTheOriginalTags(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			s, d, batches := threeTagsIntoOne(t)
			for _, i := range order {
				undo(t, s, admin, batches[i])
			}
			want(t, d, "1:Acme:bills 2:Acme:bills,misc,tax 3:Acme:tax 4:Zed:bills")
		})
	}
}

func TestUndoingATagMergeSkipsADocumentThatNoLongerHasTheTarget(t *testing.T) {
	s, d := setup(t)
	batch := merge(t, s, taxonomy.Tag, 1, 2)
	run(t, d, `DELETE FROM document_tags WHERE document_id = 1`)
	counted(t, undo(t, s, admin, batch), 2, 1, 0)
	want(t, d, "1:Acme: 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
}

func TestUndoingAMergeOfNamesThatDifferByAnApostropheMakesTheOldOneAgain(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO senders (id, name) VALUES (8, 'Sam''s'), (9, 'Sam’s');
		UPDATE documents SET sender_id = 8 WHERE id = 4`)
	before := docs(t, d)
	counted(t, undo(t, s, admin, merge(t, s, taxonomy.Sender, 8, 9)), 1, 0, 0)
	want(t, d, before)
}

// homeAdmin may change the lists but sees only what is in Home.
var homeAdmin = authz.Principal{UserID: 7, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}

func TestOnlyThoseWhoMayChangeSettingsSeeTheChanges(t *testing.T) {
	s, _ := setup(t)
	if _, err := s.Changes(ctx, homeGuy, false, 0); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Errorf("err = %v", err)
	}
}

func TestSomeoneElsesUndoneChangeStaysHidden(t *testing.T) {
	s, _ := setup(t)
	batch := merge(t, s, taxonomy.Sender, 1, 2)
	undo(t, s, admin, batch)
	for _, b := range []string{batch, last(t, s)} {
		if _, err := s.Undo(ctx, homeAdmin, b); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v", err)
		}
	}
}

func TestALaterChangeSaysNothingAboutItselfToSomeoneWithPartialSight(t *testing.T) {
	s, _ := setup(t)
	first := merge(t, s, taxonomy.Sender, 1, 2)
	rename(t, s, taxonomy.Sender, 2, "Zed Ltd")
	var blocked *taxonomy.LaterChangeError
	if _, err := s.Undo(ctx, homeAdmin, first); !errors.As(err, &blocked) || blocked.Later != (taxonomy.Change{}) {
		t.Errorf("err = %v %+v", err, blocked)
	}
}

func TestUndoingARenameNeedsReachOfEveryDocumentWithTheValue(t *testing.T) {
	s, d := setup(t)
	batch := rename(t, s, taxonomy.Sender, 1, "Acme Ltd")
	before := docs(t, d)
	if _, err := s.Undo(ctx, homeAdmin, batch); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	want(t, d, before)
}

func TestUndoingARenameDoesNotTellOfAHiddenValueHoldingTheOldName(t *testing.T) {
	s, d := setup(t)
	run(t, d, `UPDATE documents SET sender_id = 3 WHERE id = 1`)
	batch := rename(t, s, taxonomy.Sender, 3, "Globex")
	run(t, d, `INSERT INTO senders (id, name) VALUES (9, 'Unused'); UPDATE documents SET sender_id = 9 WHERE id = 4`)
	if _, err := s.Undo(ctx, homeAdmin, batch); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("err = %v", err)
	}
}
