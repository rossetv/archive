package taxonomy_test

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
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

// forget removes the other name a merge or rename left, so that the name can be
// made a value of its own again.
func forget(t *testing.T, s *taxonomy.Service, kind string, id int64, name string) {
	t.Helper()
	if err := s.RemoveName(ctx, admin, kind, id, name); err != nil {
		t.Fatal(err)
	}
}

func TestUndoingAMergeSparesDocumentsChangedSinceAndCountsThePurged(t *testing.T) {
	s, d := setup(t)
	batch := merge(t, s, taxonomy.Sender, 1, 2)
	run(t, d, `UPDATE documents SET sender_id = 3 WHERE id = 1; DELETE FROM documents WHERE id = 2`)
	counted(t, undo(t, s, trashManager, batch), 1, 2, 0)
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
	counted(t, undo(t, s, trashManager, batch), 2, 1, 0)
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
	counted(t, undo(t, s, trashManager, batch), 3, 0, 0)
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
	sam := authz.Principal{UserID: 2, Perms: authz.View | authz.ManageSettings | authz.Trash, Collections: []int64{1}}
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
	counted(t, undo(t, s, trashManager, batch), 3, 0, 0)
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

// lookAlikes are pairs of names that can both be stored, as values 8 and 9.
var lookAlikes = map[string]struct {
	eight, nine string
	gone        int64
}{
	"with a joiner":    {"\u0d28\u0d4d\u200d", "\u0d28\u0d4d", 8},
	"without a joiner": {"\u0d28\u0d4d\u200d", "\u0d28\u0d4d", 9},
	"plain apostrophe": {"Sam's", "Sam’s", 8},
	"curly apostrophe": {"Sam's", "Sam’s", 9},
}

func TestUndoingARemovalNeverTakesALookAlikeName(t *testing.T) {
	for change, gone := range map[string]func(*testing.T, *taxonomy.Service, int64) string{
		"merge":  func(t *testing.T, s *taxonomy.Service, id int64) string { return merge(t, s, taxonomy.Sender, id, 2) },
		"delete": func(t *testing.T, s *taxonomy.Service, id int64) string { return remove(t, s, taxonomy.Sender, id) },
	} {
		for name, c := range lookAlikes {
			t.Run(change+" "+name, func(t *testing.T) {
				s, d := setup(t)
				if _, err := d.W.Exec(`INSERT INTO senders (id, name) VALUES (8, ?), (9, ?)`, c.eight, c.nine); err != nil {
					t.Fatal(err)
				}
				run(t, d, fmt.Sprintf(`UPDATE documents SET sender_id = %d WHERE id = 4`, c.gone))
				before := docs(t, d)
				counted(t, undo(t, s, admin, gone(t, s, c.gone)), 1, 0, 0)
				want(t, d, before)
			})
		}
	}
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

func TestUndoingADeleteOrAMergeWaitsForARenameThatTookTheName(t *testing.T) {
	for name, gone := range map[string]func(*testing.T, *taxonomy.Service) string{
		"delete": func(t *testing.T, s *taxonomy.Service) string { return remove(t, s, taxonomy.Sender, 1) },
		"merge":  func(t *testing.T, s *taxonomy.Service) string { return merge(t, s, taxonomy.Sender, 1, 3) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			before := docs(t, d)
			first := gone(t, s)
			taker := rename(t, s, taxonomy.Sender, 2, "acme")
			var blocked *taxonomy.LaterChangeError
			if _, err := s.Undo(ctx, admin, first); !errors.As(err, &blocked) || blocked.Later.Batch != taker {
				t.Fatalf("err = %v %+v", err, blocked)
			}
			undo(t, s, admin, taker)
			undo(t, s, admin, first)
			want(t, d, before)
		})
	}
}

func TestUndoingARenameWaitsForTheRemovalOfAValueThatTookTheOldName(t *testing.T) {
	s, d := setup(t)
	before := docs(t, d)
	first := rename(t, s, taxonomy.Sender, 1, "Acme Ltd")
	second := rename(t, s, taxonomy.Sender, 2, "Acme")
	gone := remove(t, s, taxonomy.Sender, 2)
	var blocked *taxonomy.LaterChangeError
	if _, err := s.Undo(ctx, admin, first); !errors.As(err, &blocked) || blocked.Later.Batch != gone {
		t.Fatalf("err = %v %+v", err, blocked)
	}
	undo(t, s, admin, gone)
	undo(t, s, admin, second)
	undo(t, s, admin, first)
	want(t, d, before)
}

func TestUndoingAListChangeFromADocumentsHistorySwapsOnlyItsTag(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'target')`)
	first := merge(t, s, taxonomy.Tag, 1, 3)
	merge(t, s, taxonomy.Tag, 2, 3)
	undo(t, s, admin, first)
	var id int64
	if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 2`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
		t.Fatal(err)
	}
	want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
}

func TestUndoingAListChangeFromADocumentsHistoryFindsATagMadeAgain(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'target')`)
	merge(t, s, taxonomy.Tag, 1, 3)
	var id int64
	if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	gone := remove(t, s, taxonomy.Tag, 3)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'other')`)
	undo(t, s, admin, gone)
	if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
		t.Fatal(err)
	}
	want(t, d, "1:Acme:bills 2:Acme:target,tax 3:Acme: 4:Zed:target")
}

// An undo in Settings leaves no entry of its own, so undoing an edit made
// between the two must not take what it put back.
func TestATagPutBackInSettingsStaysWhenALaterEditIsUndone(t *testing.T) {
	s, d := setup(t)
	st := store.New(d)
	batch := remove(t, s, taxonomy.Tag, 1)
	doc, err := st.Edit(ctx, editor, 1, api.PatchRequest{AddTags: []api.SetRef{{ID: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	undo(t, s, admin, batch)
	if _, err := st.Undo(ctx, editor, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
}

// lists is every sender and tag name, and what each document carries.
func lists(t *testing.T, d *db.DB) string {
	t.Helper()
	var s string
	if err := d.R.QueryRow(`SELECT (SELECT group_concat(name, ',') FROM (SELECT name FROM senders ORDER BY name)) || ' | ' ||
		(SELECT group_concat(name, ',') FROM (SELECT name FROM tags ORDER BY name))`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s + " | " + docs(t, d)
}

// randomChange renames, merges or deletes one sender or tag.
func randomChange(t *testing.T, s *taxonomy.Service, r *rand.Rand) string {
	t.Helper()
	kind, table := taxonomy.Sender, "senders"
	if r.IntN(2) == 0 {
		kind, table = taxonomy.Tag, "tags"
	}
	var ids []int64
	rows, err := s.DB.R.Query("SELECT id FROM " + table + " ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 {
		return "nothing"
	}
	r.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	// Few names, so that renames keep meeting names that are or were in use.
	names := []string{"Acme", "Zed", "bills", "tax", "spare"}
	name := names[r.IntN(len(names))]
	switch n := r.IntN(3); {
	case n == 0:
		_, _, err = s.Rename(ctx, admin, kind, ids[0], name)
		name = fmt.Sprintf("rename %s %d to %s", kind, ids[0], name)
	case n == 1 && len(ids) > 1:
		err = s.Merge(ctx, admin, kind, ids[0], ids[1])
		name = fmt.Sprintf("merge %s %d into %d", kind, ids[0], ids[1])
	default:
		err = s.Delete(ctx, admin, kind, ids[0])
		name = fmt.Sprintf("delete %s %d", kind, ids[0])
	}
	if err != nil {
		t.Fatal(name, err)
	}
	return name
}

// undoAny undoes one of the changes, going to the one named whenever it is told
// to undo another first. When none can be, it returns the names that are taken,
// each with the batch that wants it.
func undoAny(t *testing.T, s *taxonomy.Service, r *rand.Rand, batches []string) (bool, [][2]string) {
	t.Helper()
	var held [][2]string
	for _, i := range r.Perm(len(batches)) {
		for batch := batches[i]; ; {
			_, err := s.Undo(ctx, admin, batch)
			var later *taxonomy.LaterChangeError
			var taken *taxonomy.NameTakenError
			switch {
			case err == nil:
				return true, nil
			case errors.As(err, &later):
				batch = later.Later.Batch
				continue
			case errors.As(err, &taken):
				held = append(held, [2]string{batch, taken.Name})
			default:
				t.Log(err)
			}
			break
		}
	}
	return false, held
}

// standing returns the batches that still have something to undo, and every
// change by its batch.
func standing(t *testing.T, s *taxonomy.Service) ([]string, map[string]taxonomy.Change) {
	t.Helper()
	changes, err := s.Changes(ctx, admin, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	all := map[string]taxonomy.Change{}
	for _, c := range changes {
		all[c.Batch] = c
		if c.Action != taxonomy.ActionUndo && !c.Undone {
			left = append(left, c.Batch)
		}
	}
	return left, all
}

// startLists fills the lists and the documents afresh.
func startLists(t *testing.T, d *db.DB) {
	t.Helper()
	run(t, d, `DELETE FROM value_changes; DELETE FROM history; DELETE FROM document_tags; DELETE FROM documents WHERE id > 4;
		DELETE FROM senders; DELETE FROM tags;
		UPDATE documents SET sender_id = NULL;
		INSERT INTO senders (id, name) VALUES (1, 'Acme'), (2, 'Zed'), (3, 'Unused');
		INSERT INTO tags (id, name) VALUES (1, 'bills'), (2, 'tax'), (3, 'paid');
		UPDATE documents SET sender_id = CASE id WHEN 4 THEN 2 ELSE 1 END;
		INSERT INTO document_tags VALUES (1,1),(2,1),(2,2),(2,3),(3,2),(4,1),(4,3)`)
}

func TestUndoingEveryChangeInAnyOrderEndsWhereItStarted(t *testing.T) {
	s, d := setup(t)
	for seed := range uint64(300) {
		startLists(t, d)
		before := lists(t, d)
		r := rand.New(rand.NewPCG(seed, 1))
		var made []string
		for range 2 + r.IntN(4) {
			made = append(made, randomChange(t, s, r))
		}
		for {
			left, _ := standing(t, s)
			if len(left) == 0 {
				break
			}
			if ok, _ := undoAny(t, s, r, left); !ok {
				t.Fatalf("seed %d, %v: %d changes cannot be undone", seed, made, len(left))
			}
		}
		if got := lists(t, d); got != before {
			t.Fatalf("seed %d, %v:\n got %s\nwant %s", seed, made, got, before)
		}
	}
}

// fileNew files a new document under a sender or tag name that nothing holds,
// some in other capitals, if there is such a name.
func fileNew(t *testing.T, d *db.DB, r *rand.Rand) {
	t.Helper()
	kind, table := taxonomy.Sender, "senders"
	if r.IntN(2) == 0 {
		kind, table = taxonomy.Tag, "tags"
	}
	names := []string{"Acme", "Zed", "bills", "tax", "paid"}
	name := names[r.IntN(len(names))]
	if r.IntN(3) == 0 {
		name = strings.ToUpper(name)
	}
	if err := d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := db.Named(ctx, tx, table, name, 0); !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		value, err := taxonomy.Upsert(ctx, tx, kind, name)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, sha256, source, created_at, updated_at)
			VALUES (1, 1, 'New', ?, 'upload', 1, 1)`, strings.Repeat("0", 64))
		if err != nil {
			return err
		}
		doc, err := res.LastInsertId()
		if err != nil {
			return err
		}
		query := "UPDATE documents SET sender_id = ?1 WHERE id = ?2"
		if kind == taxonomy.Tag {
			query = "INSERT INTO document_tags (tag_id, document_id) VALUES (?1, ?2)"
		}
		_, err = tx.ExecContext(ctx, query, value, doc)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// A name a change freed may be in use again by the time it is undone.
func TestAPersonCanAlwaysGetEveryChangeUndone(t *testing.T) {
	s, d := setup(t)
	for seed := range uint64(150) {
		startLists(t, d)
		byHand := map[string]string{} // the name each value renamed by hand had
		// The documents there before. A value made again may be in other capitals,
		// and one renamed by hand stands for the name it had.
		first := func() string {
			var lines []string
			for _, line := range strings.Split(docs(t, d), " ")[:4] {
				part := strings.Split(line, ":")
				tags := strings.Split(part[2], ",")
				for i, name := range append(tags, part[1]) {
					for byHand[name] != "" {
						name = byHand[name]
					}
					if i < len(tags) {
						tags[i] = strings.ToLower(name)
					} else {
						part[1] = strings.ToLower(name)
					}
				}
				slices.Sort(tags)
				lines = append(lines, part[0]+":"+part[1]+":"+strings.Join(tags, ","))
			}
			return strings.Join(lines, " ")
		}
		before := first()
		r := rand.New(rand.NewPCG(seed, 2))
		var made []string
		for range 2 + r.IntN(4) {
			made = append(made, randomChange(t, s, r))
			fileNew(t, d, r)
		}
		// The changes to get undone; what is renamed by hand on the way may stay.
		wanted, _ := standing(t, s)
		for step := 0; ; step++ {
			left, all := standing(t, s)
			left = slices.DeleteFunc(left, func(b string) bool { return !slices.Contains(wanted, b) })
			if len(left) == 0 {
				break
			}
			ok, held := undoAny(t, s, r, left)
			if ok {
				continue
			}
			if len(held) == 0 || step > 50 {
				t.Fatalf("seed %d, %v: stuck with %d changes", seed, made, len(left))
			}
			// By hand: the value in the way gets another name.
			kind, table := all[held[0][0]].Kind, "senders"
			if kind == taxonomy.Tag {
				table = "tags"
			}
			id, err := db.Named(ctx, d.R, table, held[0][1], 0)
			if err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("hand-%d", step)
			byHand[name] = held[0][1]
			if _, _, err := s.Rename(ctx, admin, kind, id, name); err != nil {
				t.Fatal(err)
			}
		}
		if got := first(); got != before {
			t.Fatalf("seed %d, %v:\n got %s\nwant %s", seed, made, got, before)
		}
	}
}

func TestUndoingADeleteOrAMergeWaitsForALaterMergeIntoTheNameMadeAgain(t *testing.T) {
	for name, gone := range map[string]func(*testing.T, *taxonomy.Service) string{
		"delete": func(t *testing.T, s *taxonomy.Service) string { return remove(t, s, taxonomy.Tag, 1) },
		"merge":  func(t *testing.T, s *taxonomy.Service) string { return merge(t, s, taxonomy.Tag, 1, 3) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'paid')`)
			before := docs(t, d)
			first := gone(t, s)
			if name == "merge" {
				forget(t, s, taxonomy.Tag, 3, "bills")
			}
			var made int64
			if err := d.Write(ctx, func(tx *sql.Tx) (err error) {
				made, err = taxonomy.Upsert(ctx, tx, taxonomy.Tag, "bills")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			second := merge(t, s, taxonomy.Tag, 2, made)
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

func TestARenameCanBeUndoneOnceTheNewValueOfItsOldNameIsOutOfTheWay(t *testing.T) {
	for name, clear := range map[string]func(*testing.T, *taxonomy.Service, int64){
		"renamed": func(t *testing.T, s *taxonomy.Service, id int64) { rename(t, s, taxonomy.Sender, id, "Zed two") },
		"deleted": func(t *testing.T, s *taxonomy.Service, id int64) { remove(t, s, taxonomy.Sender, id) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			batch := rename(t, s, taxonomy.Sender, 2, "Zed Ltd")
			forget(t, s, taxonomy.Sender, 2, "Zed")
			var id int64
			if err := d.Write(ctx, func(tx *sql.Tx) (err error) {
				id, err = taxonomy.Upsert(ctx, tx, taxonomy.Sender, "Zed")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			var taken *taxonomy.NameTakenError
			if _, err := s.Undo(ctx, admin, batch); !errors.As(err, &taken) {
				t.Fatalf("err = %v", err)
			}
			clear(t, s, id)
			undo(t, s, admin, batch)
			want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
		})
	}
}

func TestUndoingAListChangeFromADocumentsHistoryMakesTheLookAlikeAgain(t *testing.T) {
	for kind, attach := range map[string]string{
		taxonomy.Sender: `INSERT INTO senders (id, name) VALUES (8, 'Sam''s'), (9, 'Sam’s'); UPDATE documents SET sender_id = 8 WHERE id = 1`,
		taxonomy.Tag:    `INSERT INTO tags (id, name) VALUES (8, 'Sam''s'), (9, 'Sam’s'); INSERT INTO document_tags VALUES (1, 8)`,
	} {
		t.Run(kind, func(t *testing.T) {
			s, d := setup(t)
			run(t, d, attach)
			before := values(t, d)
			merge(t, s, kind, 8, 9)
			var id int64
			if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 1`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
				t.Fatal(err)
			}
			if got := values(t, d); got != before {
				t.Errorf("got %q, want %q", got, before)
			}
		})
	}
}

// reuse deletes a value, has a newly filed document make it again in other
// capitals, and undoes the delete.
func reuse(t *testing.T, s *taxonomy.Service, d *db.DB, kind string, id int64, name string) {
	t.Helper()
	gone := remove(t, s, kind, id)
	if err := d.Write(ctx, func(tx *sql.Tx) error { _, err := taxonomy.Upsert(ctx, tx, kind, name); return err }); err != nil {
		t.Fatal(err)
	}
	undo(t, s, admin, gone)
}

func TestUndoingARenameFindsItsValueSpeltInOtherCapitals(t *testing.T) {
	s, d := setup(t)
	batch := rename(t, s, taxonomy.Sender, 2, "Zed Ltd")
	reuse(t, s, d, taxonomy.Sender, 2, "ZED LTD")
	undo(t, s, admin, batch)
	want(t, d, "1:Acme:bills 2:Acme:bills,tax 3:Acme: 4:Zed:bills")
}

func TestUndoingTagMergesHoldsWhenTheTargetIsSpeltInOtherCapitalsSince(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'paid'); INSERT INTO document_tags VALUES (1, 3)`)
	first := merge(t, s, taxonomy.Tag, 1, 2)
	reuse(t, s, d, taxonomy.Tag, 2, "TAX")
	var made int64
	if err := d.R.QueryRow(`SELECT id FROM tags WHERE name = 'TAX'`).Scan(&made); err != nil {
		t.Fatal(err)
	}
	second := merge(t, s, taxonomy.Tag, 3, made)
	undo(t, s, admin, first)
	undo(t, s, admin, second)
	want(t, d, "1:Acme:bills,paid 2:Acme:bills,TAX 3:Acme: 4:Zed:bills")
}

// SQLite ignores the case of ASCII letters only.
func TestUndoingAListChangeFromADocumentsHistoryReusesANonASCIINameInOtherCapitals(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO senders (id, name) VALUES (8, 'Águas'); UPDATE documents SET sender_id = 8 WHERE id = 1`)
	merge(t, s, taxonomy.Sender, 8, 2)
	var id int64
	if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	run(t, d, `INSERT INTO senders (id, name) VALUES (9, 'águas')`)
	if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
		t.Fatal(err)
	}
	if got := values(t, d); got != "águas/bills" {
		t.Errorf("got %q", got)
	}
}

func TestUndoingAMergeIsNotHeldUpByALaterMergeIntoTheSameTarget(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO senders (id, name) VALUES (8, 'O’Brien'), (9, 'O''Brien');
		UPDATE documents SET sender_id = 8 WHERE id = 1; UPDATE documents SET sender_id = 9 WHERE id = 2`)
	first := merge(t, s, taxonomy.Sender, 8, 9)
	later := merge(t, s, taxonomy.Sender, 2, 9)
	counted(t, undo(t, s, admin, first), 1, 0, 0)
	want(t, d, "1:O’Brien:bills 2:O'Brien:bills,tax 3:Acme: 4:O'Brien:bills")
	counted(t, undo(t, s, admin, later), 1, 0, 0)
	want(t, d, "1:O’Brien:bills 2:O'Brien:bills,tax 3:Acme: 4:Zed:bills")
}
