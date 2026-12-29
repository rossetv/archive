package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/settings"
)

// aiBlocked values: a document the AI stopped, one filed with pages left because
// the reading model was given up on, and one whose pages left were not asked for,
// the key, account or connection failing first. Saving the AI settings restarts
// all of them.
const (
	stoppedByAI     = 1
	pagesLeftByAI   = 2
	pagesNeverAsked = 3
)

// inUse is the AI settings, and the clients for their keys, as last looked at.
type inUse struct {
	cfg     settings.AI
	clients map[string]*ai.Client // by provider; none where there is no key
}

// steps says which AI steps have another provider, model or key.
type steps struct{ read, classify, embed bool }

// changes compares the settings and keys with those last looked at, and
// remembers them.
func (p *Pipeline) changes(ctx context.Context) (steps, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return steps{}, err
	}
	now := &inUse{cfg: cfg, clients: map[string]*ai.Client{}}
	for _, c := range []settings.AIChoice{cfg.OCR, cfg.Classify, cfg.Embed} {
		if client, err := p.client(ctx, c); err == nil {
			now.clients[c.Provider] = client
		}
	}
	was := p.seen
	p.seen = now
	if was == nil {
		return steps{true, true, true}, nil
	}
	differs := func(before, after settings.AIChoice) bool {
		x, y := was.clients[before.Provider], now.clients[after.Provider]
		return before != after || (x == nil) != (y == nil) || x != nil && !x.SameAs(y)
	}
	return steps{differs(was.cfg.OCR, cfg.OCR), differs(was.cfg.Classify, cfg.Classify), differs(was.cfg.Embed, cfg.Embed)}, nil
}

// restarts reports whether a restart from kind would run on something that
// changed; nil stands for a person asking to try again. readingOnly is a
// document that only its unread pages bring back.
func (s *steps) restarts(kind string, readingOnly, hasText, classified bool) bool {
	switch {
	case s == nil:
		return true
	case readingOnly:
		return s.read
	case kind == KindExtract:
		return s.read || hasText && s.classify
	case kind == KindClassify:
		// Embedding turned off leaves one it stopped to be filed again.
		return s.classify || classified && s.embed
	}
	return s.embed
}

// filed is how a document stood before it was restarted for its missed pages
// alone, or after a person accepted it with no text, carried by the jobs of that
// restart.
type filed struct {
	Step     string `json:"step"`
	Reason   string `json:"reason"`
	Missed   []int  `json:"missed"`
	Accepted bool   `json:"accepted,omitempty"`
	Entry    int64  `json:"entry,omitempty"` // the history entry that says it is read again
	// Status is set for a whole reading of a filed document, which is given back
	// only where it fails.
	Status  string `json:"status,omitempty"`
	Blocked int    `json:"blocked,omitempty"` // ai_blocked
	Doubt   bool   `json:"doubt,omitempty"`
}

// restoreIfNothingRead gives the document back what it had when the restart
// has read none of its missed pages, so that nothing more is spent on it. An
// accepted one stays accepted while no page has any text. read says the pages
// were asked for and answered, not refused; again that nothing was asked of them
// yet, so that a working key should still read an accepted one.
func (p *Pipeline) restoreIfNothingRead(ctx context.Context, tx *sql.Tx, id int64, was *filed, read, again bool) (bool, error) {
	if was.Status != "" {
		return true, p.giveBack(ctx, tx, id, was)
	}
	missed, err := missedPages(ctx, tx, id)
	if err != nil {
		return false, err
	}
	status, blocked := "needs_look", pagesLeftByAI
	if again {
		blocked = pagesNeverAsked
	}
	if was.Accepted {
		var text bool
		if err := tx.QueryRowContext(ctx, `SELECT `+withText+` FROM documents d WHERE d.id = ?`, id).Scan(&text); err != nil || text {
			return false, err
		}
		// Pages read as blank are not paid for again.
		status, blocked = "ready", 0
		if !read || len(missed) > 0 {
			blocked = pagesLeftByAI
			if again {
				blocked = stoppedByAI
			}
		}
		// Nothing replaced the acceptance, so it can be undone again.
		if _, err := tx.ExecContext(ctx, `DELETE FROM history WHERE id = ?`, was.Entry); err != nil {
			return false, err
		}
	} else {
		for _, n := range was.Missed {
			if !slices.Contains(missed, n) {
				return false, nil
			}
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE documents SET status = ?, step = ?, reason = ?, ai_blocked = ?, updated_at = ? WHERE id = ?`,
		status, was.Step, was.Reason, blocked, p.Now().Unix(), id)
	return true, err
}

// readingFailed is aiFailure for the reading, which a restart survives: a
// temporary failure is tried again, and any other restores the document.
func (p *Pipeline) readingFailed(ctx context.Context, id int64, was *filed, err error) error {
	return p.callFailed(ctx, id, was, KindOCR, err)
}

// callFailed is readingFailed for a job of any kind.
func (p *Pipeline) callFailed(ctx context.Context, id int64, was *filed, kind string, err error) error {
	if was == nil {
		return p.aiFailure(ctx, id, kind, err)
	}
	var e *ai.Error
	if !errors.Is(err, ErrNoKey) && (!errors.As(err, &e) || e.Kind == ai.Temporary) {
		return err
	}
	restored := false
	if werr := p.DB.Write(ctx, func(tx *sql.Tx) (werr error) {
		restored, werr = p.restoreIfNothingRead(ctx, tx, id, was, false, !refusedPage(err))
		return werr
	}); werr != nil || restored {
		return werr
	}
	return p.aiFailure(ctx, id, kind, err)
}
