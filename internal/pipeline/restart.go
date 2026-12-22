package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/ai"
)

// aiBlocked values: a document the AI stopped, and one filed with pages left
// because the reading model was given up on. Saving the AI settings restarts both.
const (
	stoppedByAI   = 1
	pagesLeftByAI = 2
)

// filed is how a document stood before it was restarted for its missed pages
// alone, carried by the jobs of that restart.
type filed struct {
	Step   string `json:"step"`
	Reason string `json:"reason"`
	Missed []int  `json:"missed"`
}

// restoreIfNothingRead gives the document back what it had when the restart
// has read none of its missed pages, so that nothing more is spent on it.
func (p *Pipeline) restoreIfNothingRead(ctx context.Context, tx *sql.Tx, id int64, was *filed) (bool, error) {
	missed, err := missedPages(ctx, tx, id)
	if err != nil {
		return false, err
	}
	for _, n := range was.Missed {
		if !slices.Contains(missed, n) {
			return false, nil
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE documents SET status = 'needs_look', step = ?, reason = ?, ai_blocked = ?, updated_at = ? WHERE id = ?`,
		was.Step, was.Reason, pagesLeftByAI, p.Now().Unix(), id)
	return true, err
}

// readingFailed is aiFailure for the reading, which a restart survives: a
// temporary failure is tried again, and any other restores the document.
func (p *Pipeline) readingFailed(ctx context.Context, id int64, was *filed, err error) error {
	if was == nil {
		return p.aiFailure(ctx, id, KindOCR, err)
	}
	var e *ai.Error
	if !errors.Is(err, ErrNoKey) && (!errors.As(err, &e) || e.Kind == ai.Temporary) {
		return err
	}
	restored := false
	if werr := p.DB.Write(ctx, func(tx *sql.Tx) (werr error) {
		restored, werr = p.restoreIfNothingRead(ctx, tx, id, was)
		return werr
	}); werr != nil || restored {
		return werr
	}
	return p.aiFailure(ctx, id, KindOCR, err)
}
