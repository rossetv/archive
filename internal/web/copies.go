package web

// Two scans of one paper: the answer to which of them to keep, and the line an
// answer makes in Activity.

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/store"
)

// answerCopy answers POST /api/copies/{id}/answer (perm edit and trash). A pair
// the caller may not answer is answered as one that does not exist.
func (d *Docs) answerCopy(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	var req api.CopyAnswerRequest
	if !docsDecode(w, r, &req) {
		return
	}
	out, err := d.Store.AnswerCopy(r.Context(), docsPrincipal(r), id, req.Answer)
	// Of the store's refusals, only those of a question that cannot be answered
	// now come with a sentence; a bad answer comes without.
	var refused interface{ Text() string }
	switch {
	case errors.Is(err, store.ErrInvalid) && errors.As(err, &refused):
		Error(w, http.StatusConflict, refused.Text())
	case errors.Is(err, store.ErrInvalid):
		Error(w, http.StatusBadRequest, `answer must be "new", "old" or "both"`)
	case err != nil:
		docsFail(w, err)
	default:
		JSON(w, http.StatusOK, out)
	}
}

// copyAnswered is an answer as its line in Activity tells it.
type copyAnswered struct {
	what, who string
	undone    bool
}

var copyWords = map[string]string{"new": "Kept the new scan of ", "old": "Kept the old scan of ", "both": "Kept both scans of "}

// copyChanges is the newest limit answers p may hear of, each once: an answer is
// in the history of both papers, and told by the entry of the one kept.
func (d *Docs) copyChanges(ctx context.Context, p authz.Principal, limit int) ([]claudeEntry, error) {
	vis, args := papersInReach(p)
	seen, seenArgs := store.CopyEntryVisible(p, "h")
	//nolint:gosec // the conditions are built by authz.Visible and store.CopyEntryVisible
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, h.at, COALESCE(h.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.new ->> '$.answer', COALESCE(NULLIF(d.title, ''), d.filename), h.undone_at IS NOT NULL
		FROM copy_pairs cp CROSS JOIN history h ON h.document_id IN (cp.old_id, cp.new_id) AND h.field = 'copy' AND h.new ->> '$.pair' = cp.id
		CROSS JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id
		WHERE IIF(h.new ->> '$.answer' = 'both', h.document_id = cp.asks_id, h.new ->> '$.this' = h.new ->> '$.answer')
		AND `+vis+` AND `+seen+` ORDER BY h.at DESC, h.id DESC LIMIT `+strconv.Itoa(limit), append(args, seenArgs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claudeEntry
	for rows.Next() {
		c := claudeEntry{answer: &copyAnswered{}}
		var answer, title string
		if err := rows.Scan(&c.id, &c.at, &c.user, &c.answer.who, &answer, &title, &c.answer.undone); err != nil {
			return nil, err
		}
		c.answer.what = copyWords[answer] + inQuotes(title)
		out = append(out, c)
	}
	return out, rows.Err()
}

// copyLine is the line of an answer as the API gives it. Its Undo takes back the
// whole answer, so it has no sheet.
func (d *Docs) copyLine(ctx context.Context, p authz.Principal, c claudeEntry) (api.ChangeLine, error) {
	out := api.ChangeLine{ID: c.row(), First: c.row(), At: settingsTime(c.at), From: settingsTime(c.at),
		What: c.answer.what, Who: c.answer.who, Maker: c.user, Documents: 1, Changes: 1, Undone: c.answer.undone}
	if c.answer.undone {
		out.TakenBack = 1
		return out, nil
	}
	ok, err := d.Store.OffersUndo(ctx, p, []int64{c.id})
	if ok {
		out.Undo = "/api/history/" + strconv.FormatInt(c.id, 10) + "/undo"
	}
	return out, err
}
