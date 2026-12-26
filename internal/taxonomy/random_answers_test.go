package taxonomy_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/store"
)

// Answers in Review, edits, renames, merges, IDs in Settings and undos in any order: a value a
// person gave is always marked as theirs, and once all is undone every document
// has the account and the mark it began with, and no account is left over. These
// seeds each fail without some safeguard.
func TestUndoingEveryAnswerLeavesAccountsAndMarksAsTheyBegan(t *testing.T) {
	for _, seed := range []uint64{2, 6, 11, 17, 29, 34, 78, 125, 147} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			answerAndUndo(t, rand.New(rand.NewPCG(seed, 0)))
		})
	}
}

func answerAndUndo(t *testing.T, r *rand.Rand) {
	k := addedKinds[slices.IndexFunc(addedKinds, func(k listKind) bool { return k.holds == attributes.ID })]
	ids := []string{"1111-11", "2222-22", "3333-33", "4444-44"} // the last two are new
	docs := []int64{1, 2, 4}
	s, d := setupList(t, k, ids[:2]...)
	give(t, d, k, 1, 1)
	give(t, d, k, 2, 2)
	run(t, d, `INSERT INTO document_by_hand (document_id, attribute_id) SELECT 2, attribute_id FROM document_values WHERE document_id = 2;
		UPDATE documents SET status = 'ready', step = '', reason = '', awaiting_rules = 0`)
	docStore := store.New(d)
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	docStore.Now = func() time.Time { at = at.Add(time.Second); return at }
	s.Now = docStore.Now

	column := func(query string, args ...any) []string {
		rows, err := d.R.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	taken := false // an ID off its account in Settings, which can leave one that is not an answer's
	holds := func() string {
		return strings.Join(column(`SELECT document_id || ':' || printed FROM document_values ORDER BY 1`), " ") + " by hand " +
			strings.Join(column(`SELECT document_id FROM document_by_hand ORDER BY 1`), " ") + " accounts " +
			strings.Join(column(`SELECT name FROM attribute_values v WHERE NOT ? AND id > 2 AND name NOT IN ('1111-11', '2222-22') AND (SELECT COUNT(*) FROM attribute_ids WHERE value_id = v.id) = 1
				AND NOT EXISTS (SELECT 1 FROM value_changes c WHERE v.id IN (c.old_id, c.new_id)) ORDER BY 1`, taken), " ")
	}
	began := holds()
	var log []string
	note := func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }
	pick := func(from []string) string { return from[r.IntN(len(from))] }
	account := func(c api.AttributeChange) map[string]api.AttributeChange {
		return map[string]api.AttributeChange{k.kind: c}
	}

	entries := func() []string {
		return column(`SELECT id FROM history WHERE undone_at IS NULL AND field <> 'settled' ORDER BY id DESC`)
	}
	batches := func() []string {
		return column(`SELECT batch FROM value_changes c WHERE action <> 'undo' AND (undone_at IS NULL
			OR EXISTS (SELECT 1 FROM history h WHERE h.batch = c.batch AND h.undone_at IS NULL)) ORDER BY id DESC`)
	}
	undoEntry := func(id string) error {
		var n int64
		_, _ = fmt.Sscan(id, &n)
		_, err := docStore.Undo(ctx, editor, n)
		note("undo entry %s: %v", id, err)
		return err
	}
	undoBatch := func(batch string) error {
		_, err := s.Undo(ctx, admin, batch)
		note("undo change %s: %v", batch[:6], err)
		return err
	}

	titles := 0
	inSettings := map[string]bool{} // the IDs a person typed there
	for range 20 {
		doc := docs[r.IntN(len(docs))]
		req := api.PatchRequest{}
		switch op := r.IntN(11); op {
		case 0, 1: // the document asks, unless an answer it had still stands
			if len(column(`SELECT h.id FROM history h JOIN history s ON s.document_id = h.document_id AND s.field = 'settled'
				AND h.id IN (s.new, CASE WHEN s.new IS NULL THEN s.old ->> 'by' END) WHERE h.document_id = ? AND h.undone_at IS NULL
				UNION SELECT id FROM history WHERE document_id = ? AND field = 'confirmed' AND undone_at IS NULL`, doc, doc)) > 0 {
				continue
			}
			step, doubt := "retry", 1
			if r.IntN(2) == 0 {
				step, doubt = "sender", 0
			}
			run(t, d, fmt.Sprintf(`UPDATE documents SET status = 'needs_look', step = '%s', reason = 'unsure' WHERE id = %d;
				UPDATE documents SET doubt = %d WHERE id = %d`, step, doc, doubt, doc))
			note("%d asks about its %s", doc, step)
			continue
		case 2, 3:
			id := pick(ids)
			req.Attributes = account(api.AttributeChange{ID: &id})
		case 4:
			req.Attributes = account(api.AttributeChange{Clear: true})
		case 5:
			req.Attributes = account(api.AttributeChange{IDs: []string{pick(ids), pick(ids)}})
		case 6: // as it is
			req.Attributes = account(api.AttributeChange{Clear: true})
			if on := column(`SELECT printed FROM document_values WHERE document_id = ?`, doc); len(on) > 0 {
				req.Attributes = account(api.AttributeChange{ID: &on[0]})
			}
			if r.IntN(2) == 0 {
				titles++
				title := fmt.Sprintf("Bill %d", titles)
				req.Title = &title
			}
		case 7:
			if open := entries(); len(open) > 0 {
				_ = undoEntry(pick(open))
			}
			continue
		case 8:
			if open := batches(); len(open) > 0 {
				_ = undoBatch(pick(open))
			}
			continue
		case 9:
			values := column(`SELECT id FROM attribute_values ORDER BY id`)
			var from, into int64
			_, _ = fmt.Sscan(pick(values)+" "+pick(values), &from, &into)
			if from != into {
				note("merge %d into %d: %v", from, into, s.Merge(ctx, admin, k.kind, from, into))
			} else {
				_, _, err := s.Rename(ctx, admin, k.kind, from, pick([]string{"Flat", "House"}))
				note("rename %d: %v", from, err)
			}
			continue
		case 10: // the account's page in Settings
			var account int64
			_, _ = fmt.Sscan(pick(column(`SELECT id FROM attribute_values ORDER BY id`)), &account)
			id, of := pick(ids), `SELECT value_id FROM attribute_ids WHERE shown = ?`
			if had := column(of, id); len(had) == 0 {
				err := s.AddID(ctx, admin, k.kind, account, id)
				note("add %s to account %d: %v", id, account, err)
				// The undo of an edit that had put the same ID on an account takes it off.
				joined := column(`SELECT h.id FROM history h, json_each(h.new, '$.joined') j WHERE h.field = ? AND h.undone_at IS NULL AND j.value = ?`, k.kind, id)
				inSettings[id] = err == nil && len(joined) == 0
			} else {
				_, _ = fmt.Sscan(had[0], &account)
				err := s.RemoveID(ctx, admin, k.kind, account, id)
				note("take %s off account %d: %v", id, account, err)
				if err == nil {
					taken = true
					delete(inSettings, id)
				}
			}
			continue
		}
		// Only a document that asks takes an answer.
		req.Confirm = r.IntN(4) > 0 && len(column(`SELECT id FROM documents WHERE id = ? AND status = 'needs_look'`, doc)) > 0
		_, err := docStore.Edit(ctx, editor, doc, req)
		change, _ := json.Marshal(req)
		note("edit %d %s: %v", doc, change, err)
		// The newest change of a document's account, where a person made it.
		if bare := column(`SELECT h.document_id FROM history h WHERE h.field = ? AND h.undone_at IS NULL AND instr(COALESCE(h.old, ''), '"by_list":true') = 0
			AND h.id = (SELECT MAX(id) FROM history WHERE document_id = h.document_id AND field = h.field AND undone_at IS NULL)
			AND h.document_id NOT IN (SELECT document_id FROM document_by_hand)`, k.kind); len(bare) > 0 {
			t.Errorf("set by a person and not marked: %v", bare)
		}
	}

	for worked := true; worked; {
		worked = false
		open := append(entries(), batches()...)
		r.Shuffle(len(open), func(i, j int) { open[i], open[j] = open[j], open[i] })
		for _, u := range open {
			// A document that asks again keeps its earlier answers.
			run(t, d, `UPDATE documents SET status = 'ready', step = '', reason = '' WHERE status = 'needs_look'`)
			if len(u) == len(store.NewBatch()) {
				if slices.Contains(batches(), u) && undoBatch(u) == nil {
					worked = true
				}
			} else if slices.Contains(entries(), u) && undoEntry(u) == nil {
				worked = true
			}
		}
	}
	if left := append(entries(), batches()...); len(left) > 0 {
		t.Errorf("never accepted: %v", left)
	}
	for id, typed := range inSettings {
		if typed && len(column(`SELECT value_id FROM attribute_ids WHERE shown = ?`, id)) == 0 {
			t.Errorf("%s, typed in Settings, is gone", id)
		}
	}
	if got := holds(); got != began {
		t.Errorf("documents hold\n %s\nbegan with\n %s", got, began)
	}
	if t.Failed() {
		t.Log("\n" + strings.Join(log, "\n"))
	}
}
