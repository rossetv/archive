package attrchange

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/rulecheck"
)

// Prune is the nightly step: it clears what was deleted or merged longer ago
// than limits.AttributeUndo and drops what is kept only for a while. It returns
// how many attributes it cleared.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	var cleared int64
	before := s.now().Add(-limits.AttributeUndo).Unix()
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		cleared = 0
		set, err := attributes.Load(ctx, tx)
		if err != nil {
			return err
		}
		for _, a := range set {
			if a.DeletedAt == 0 || a.ClearedAt != 0 || a.DeletedAt >= before {
				continue
			}
			if err := s.clear(ctx, tx, a); err != nil {
				return err
			}
			cleared++
		}
		for _, q := range []struct {
			query string
			arg   any
		}{
			{`DELETE FROM attribute_moves WHERE batch IN (SELECT batch FROM attribute_changes WHERE at < ?)`, before},
			// History entries of a merge name its batch, which must stay known as one.
			{`DELETE FROM attribute_changes WHERE at < ? AND NOT (action = 'merge' AND EXISTS
				(SELECT 1 FROM history h WHERE h.batch = attribute_changes.batch))`, s.now().Add(-limits.AttributeChangeRetention).Unix()},
			{`DELETE FROM form_trials WHERE (provider, model, form) NOT IN
				(SELECT provider, model, form FROM form_trials ORDER BY at DESC LIMIT ?)`, limits.FormTrialsKept},
		} {
			if _, err := tx.ExecContext(ctx, q.query, q.arg); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return cleared, err
	}
	return cleared, errors.Join(rulecheck.PruneAttributes(ctx, s.DB, set), rulecheck.PruneClearers(ctx, s.DB))
}

// clear removes all a deleted attribute held. Its row stays, so that its key is
// never used again.
func (s *Service) clear(ctx context.Context, tx *sql.Tx, a attributes.Attribute) error {
	var queries []string
	switch a.Builtin {
	case "sender":
		queries = []string{`UPDATE documents SET sender_id = NULL WHERE sender_id IS NOT NULL`, `DELETE FROM senders`}
	case "type":
		queries = []string{`UPDATE documents SET type_id = NULL WHERE type_id IS NOT NULL`, `DELETE FROM types`}
	case "person":
		queries = []string{`DELETE FROM people`}
	case "tag":
		queries = []string{`DELETE FROM tags`}
	case "note":
		queries = []string{`UPDATE documents SET note = '' WHERE note <> ''`}
	}
	for _, q := range queries {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if bit := bitOf(a); bit != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET set_by_person = set_by_person & ~? WHERE set_by_person & ? <> 0`, int64(bit), int64(bit)); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM document_values WHERE attribute_id = ?1`,
		`DELETE FROM document_details WHERE attribute_id = ?1`,
		`DELETE FROM document_by_hand WHERE attribute_id = ?1`,
		`DELETE FROM attribute_fills WHERE attribute_id = ?1`,
		`DELETE FROM attribute_ids WHERE attribute_id = ?1`,
		`DELETE FROM attribute_aliases WHERE attribute_id = ?1`,
		`DELETE FROM attribute_values WHERE attribute_id = ?1`,
		`DELETE FROM attribute_moves WHERE batch IN (SELECT batch FROM attribute_changes WHERE attribute_id = ?1 OR into_id = ?1)`,
	} {
		if _, err := tx.ExecContext(ctx, q, a.ID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_guessed WHERE key = ?`, a.Key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM value_changes WHERE kind = ?`, a.Key); err != nil {
		return err
	}
	if err := forgetQuestions(ctx, tx, a.Key); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE attributes SET cleared_at = ? WHERE id = ?`, s.now().Unix(), a.ID)
	return err
}

// forgetQuestions drops the held questions about an attribute.
func forgetQuestions(ctx context.Context, tx *sql.Tx, key string) error {
	rows, err := tx.QueryContext(ctx, `SELECT document_id, doubts FROM held_questions`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	left := map[int64][]classify.Doubt{}
	for rows.Next() {
		var doc int64
		var stored string
		if err := rows.Scan(&doc, &stored); err != nil {
			return err
		}
		doubts, err := parse(stored)
		if err != nil {
			return err
		}
		n := len(doubts)
		if doubts = slices.DeleteFunc(doubts, func(d classify.Doubt) bool { return d.Field == key }); len(doubts) < n {
			left[doc] = doubts
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for doc, doubts := range left {
		if len(doubts) == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM held_questions WHERE document_id = ?`, doc); err != nil {
				return err
			}
			continue
		}
		b, err := json.Marshal(doubts)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE held_questions SET doubts = ? WHERE document_id = ?`, string(b), doc); err != nil {
			return err
		}
	}
	return nil
}
