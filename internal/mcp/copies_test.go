package mcp

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
)

// secondScan adds a scan of Alex's document that waits, with the open question
// 7 about the two.
func secondScan(t *testing.T, f *fixture) int64 {
	t.Helper()
	var id int64
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO documents (collection_id, owner_id, title, status, step, held, filename, mime, sha256, source, created_at, updated_at)
			VALUES (?, ?, 'scan.pdf', 'needs_look', 'copy', 1, 'scan.pdf', 'application/pdf', ?, 'upload', 2, 2)`,
			f.AlexCol, f.Alex.UserID, strings.Repeat("c", 64))
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, look, created_at) VALUES (7, ?1, ?2, ?2, 'open', '{}', 2)`, f.AlexDoc, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestClaudeCannotSettleAPaperThatWaitsForAChoice(t *testing.T) {
	f := newFixture(t)
	id := secondScan(t, f)
	cs := f.session(t, f.Alex)
	got, isErr := call(t, cs, "get_documents", m{"ids": []int64{id}})
	if isErr || !strings.Contains(got, "It waits for a person to answer a question about it in Archive") {
		t.Errorf("read: %s", got)
	}
	got, isErr = call(t, cs, "looks_right", m{"id": id})
	if !isErr || !strings.Contains(got, "Choose in Archive which scan to keep") {
		t.Errorf("looks_right: %v %s", isErr, got)
	}
}

func TestClaudeIsToldNothingOfAQuestionAboutAScanItCannotSee(t *testing.T) {
	f := newFixture(t)
	id := secondScan(t, f)
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE documents SET collection_id = ? WHERE id = ?`, f.SamCol, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cs := f.session(t, f.Sam)
	for _, c := range []struct {
		tool string
		args m
	}{
		{"get_documents", m{"ids": []int64{id}, "include_history": true}},
		{"looks_right", m{"id": id}},
		{"rerun_documents", m{"ids": []int64{id}, "what": "classify"}},
	} {
		got, _ := call(t, cs, c.tool, c.args)
		for _, hidden := range []string{"question", "scan to keep", alexTitle} {
			if strings.Contains(got, hidden) {
				t.Errorf("%s tells of %q: %s", c.tool, hidden, got)
			}
		}
	}
	if len(f.rerun.calls) != 0 {
		t.Errorf("read again: %v", f.rerun.calls)
	}
}

func TestClaudeCannotTakeBackAChoiceOfScan(t *testing.T) {
	f := newFixture(t)
	secondScan(t, f)
	person := f.Alex
	person.ViaClaude = false
	person.Perms |= authz.Trash
	out, err := f.Deps.Store.AnswerCopy(context.Background(), person, 7, "new")
	if err != nil {
		t.Fatal(err)
	}
	cs := f.session(t, f.Alex)
	got, _ := call(t, cs, "get_documents", m{"ids": []int64{out.Kept}, "include_history": true})
	if !strings.Contains(got, "Kept this scan instead of the old one") || strings.Contains(got, `"can_undo":true`) {
		t.Errorf("history: %s", got)
	}
	got, isErr := call(t, cs, "undo", m{"history_id": out.Entry})
	var trashed int
	if err := f.DB.R.QueryRow(`SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`).Scan(&trashed); err != nil {
		t.Fatal(err)
	}
	if !isErr || trashed != 1 {
		t.Errorf("undo: %v %s, %d in Trash", isErr, got, trashed)
	}
}

func TestAChoiceOfScanIsNoHistoryForClaudeWithoutBothScans(t *testing.T) {
	f := newFixture(t)
	id := secondScan(t, f)
	person := f.Alex
	person.ViaClaude = false
	out, err := f.Deps.Store.AnswerCopy(context.Background(), person, 7, "new")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE documents SET collection_id = ? WHERE id = ?`, f.SamCol, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cs := f.session(t, f.Sam)
	got, isErr := call(t, cs, "get_documents", m{"ids": []int64{id}, "include_history": true})
	if isErr || strings.Contains(got, "Kept this scan") {
		t.Errorf("history: %s", got)
	}
	got, isErr = call(t, cs, "undo", m{"history_id": out.Entry})
	want, wantErr := call(t, cs, "undo", m{"history_id": 999999})
	if !isErr || isErr != wantErr || got != want {
		t.Errorf("undo: %s, of a missing entry %s", got, want)
	}
}

func trashedIDs(t *testing.T, f *fixture) (out string) {
	t.Helper()
	if err := f.DB.R.QueryRow(`SELECT COALESCE(group_concat(id, ',' ORDER BY id), '') FROM documents WHERE trashed_at IS NOT NULL`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestClaudeCannotTrashAScanOfAPairThatWaits(t *testing.T) {
	f := newFixture(t)
	id := secondScan(t, f)
	cs := f.session(t, f.Alex)
	for _, scan := range []int64{f.AlexDoc, id} {
		got, isErr := call(t, cs, "move_to_trash", m{"id": scan})
		if !isErr || !strings.Contains(got, "which to keep") {
			t.Errorf("move_to_trash %d: %v %s", scan, isErr, got)
		}
	}
	got, isErr := call(t, cs, "bulk_edit", m{"ids": []int64{f.AlexDoc, id}, "op": "trash"})
	if isErr || strings.Count(got, "which to keep") != 2 {
		t.Errorf("bulk_edit: %v %s", isErr, got)
	}
	if got := trashedIDs(t, f); got != "" {
		t.Errorf("in Trash: %s", got)
	}
}

func TestClaudeTrashesAScanWhosePairItSeesOnlyHalfOf(t *testing.T) {
	f := newFixture(t)
	id := secondScan(t, f)
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE documents SET collection_id = ? WHERE id = ?`, f.SamCol, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, isErr := call(t, f.session(t, f.Sam), "move_to_trash", m{"id": id})
	if isErr || trashedIDs(t, f) != strconv.FormatInt(id, 10) {
		t.Errorf("move_to_trash: %v %s", isErr, got)
	}
}

func TestClaudeCannotPutBackTheScanAPersonDidNotKeep(t *testing.T) {
	for _, c := range []struct {
		name  string
		apart bool // the kept scan is out of the sight of whoever Claude acts for
	}{{"sees both", false}, {"sees the dropped one alone", true}} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			id := secondScan(t, f)
			person := f.Alex
			person.ViaClaude = false
			if _, err := f.Deps.Store.AnswerCopy(context.Background(), person, 7, "old"); err != nil {
				t.Fatal(err)
			}
			who := f.Alex
			if c.apart {
				who = f.Sam
				if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
					_, err := tx.Exec(`UPDATE documents SET collection_id = ? WHERE id = ?`, f.SamCol, id)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			got, isErr := call(t, f.session(t, who), "restore_from_trash", m{"id": id})
			// Out of sight of the kept one, a refusal would tell that there is one.
			want, trashed := "old", strconv.FormatInt(id, 10)
			if c.apart {
				want, trashed = "both", ""
			}
			if isErr == c.apart || !c.apart && !strings.Contains(got, "only a person can put this one back") {
				t.Errorf("restore: %v %s", isErr, got)
			}
			var answer string
			if err := f.DB.R.QueryRow(`SELECT answer FROM copy_pairs WHERE id = 7`).Scan(&answer); err != nil {
				t.Fatal(err)
			}
			if answer != want || trashedIDs(t, f) != trashed {
				t.Errorf("answer %q, in Trash %q", answer, trashedIDs(t, f))
			}
		})
	}
}
