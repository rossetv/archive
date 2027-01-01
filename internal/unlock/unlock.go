// Package unlock takes the password off a locked PDF: the paper gets a checked
// copy without it, and the password is kept for its owner's later papers.
package unlock

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

const (
	// A request waits this long for a try, well inside what a proxy allows.
	answerWait = 20 * time.Second
	// A paper is marked locked just before its reading job ends.
	runningWait = 5 * time.Second
	keptFor     = 10 * time.Minute
)

// engine is the part of pdf.Engine used here.
type engine interface {
	Unlock(ctx context.Context, path, password string, w io.Writer) (int, error)
	Looks(ctx context.Context, path, password string) ([]pdf.Look, error)
}

// Service unlocks papers. All exported fields are required.
type Service struct {
	DB       *db.DB
	Files    *files.Store
	PDF      *pdf.Engine
	Secrets  *secrets.Store
	Settings *settings.Store
	Ingest   *ingest.Service
	Store    *store.Store
	// ReadAfresh queues a paper to be read from the start, inside tx.
	ReadAfresh func(ctx context.Context, tx *sql.Tx, id int64) error
	Wake       func()
	Now        func() time.Time
	// Life ends the tries, also those that go on after their request has.
	Life context.Context

	// For tests: an engine in place of PDF, and shorter waits.
	engine                  engine
	answerWait, runningWait time.Duration

	mu    sync.Mutex
	tries map[string]*try
	busy  map[int64]bool
	wg    sync.WaitGroup
}

// try is one typed password at work. resp and err are set before done closes.
type try struct {
	user  int64
	done  chan struct{}
	resp  api.UnlockResponse
	err   error
	ended time.Time // zero while it runs; under Service.mu
}

func refusal(sentence string) error { return fmt.Errorf("%w: %s", store.ErrInvalid, sentence) }

// Wait returns once no try runs.
func (s *Service) Wait() { s.wg.Wait() }

// Try takes the password p typed on the paper id, and then tries it on every
// other locked paper p may edit. A try that takes long goes on by itself, and
// the answer then only names it for Outcome.
func (s *Service) Try(ctx context.Context, p authz.Principal, id int64, password string) (api.UnlockResponse, error) {
	var none api.UnlockResponse
	if !p.Has(authz.View) {
		return none, store.ErrNotFound
	}
	if !p.Has(authz.Edit) {
		return none, store.ErrForbidden
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	var locked bool
	err := s.DB.R.QueryRowContext(ctx, "SELECT "+store.Locked("d")+" FROM documents d WHERE d.id = ? AND "+vis,
		append([]any{id}, args...)...).Scan(&locked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return none, store.ErrNotFound
	case err != nil:
		return none, err
	case !locked:
		return none, refusal("This paper is no longer locked")
	case password == "":
		return none, refusal("Type the password")
	}

	key, t := rand.Text(), &try{user: p.UserID, done: make(chan struct{})}
	s.mu.Lock()
	if s.busy[p.UserID] {
		s.mu.Unlock()
		return none, refusal("Archive is still trying the last password")
	}
	if s.tries == nil {
		s.tries, s.busy = map[string]*try{}, map[int64]bool{}
	}
	s.prune()
	s.tries[key], s.busy[p.UserID] = t, true
	s.mu.Unlock()

	s.wg.Go(func() {
		t.resp, t.err = s.run(p.UserID, id, password)
		if t.err != nil && s.Life.Err() != nil {
			t.err = refusal("Archive is restarting. Type the password again.")
		}
		s.Wake()
		s.mu.Lock()
		t.ended = s.Now()
		delete(s.busy, p.UserID)
		s.mu.Unlock()
		close(t.done)
	})
	return s.answer(ctx, key, t)
}

// Outcome is the answer to a try Try left running.
func (s *Service) Outcome(ctx context.Context, p authz.Principal, key string) (api.UnlockResponse, error) {
	s.mu.Lock()
	s.prune()
	t := s.tries[key]
	s.mu.Unlock()
	if t == nil || t.user != p.UserID {
		return api.UnlockResponse{}, store.ErrNotFound
	}
	return s.answer(ctx, key, t)
}

// prune forgets the tries that ended long ago. The caller holds mu.
func (s *Service) prune() {
	for key, t := range s.tries {
		if !t.ended.IsZero() && s.Now().Sub(t.ended) > keptFor {
			delete(s.tries, key)
		}
	}
}

func (s *Service) answer(ctx context.Context, key string, t *try) (api.UnlockResponse, error) {
	wait := s.answerWait
	if wait == 0 {
		wait = answerWait
	}
	select {
	case <-t.done:
		return t.resp, t.err
	case <-time.After(wait):
		return api.UnlockResponse{Try: key}, nil
	case <-ctx.Done():
		return api.UnlockResponse{}, ctx.Err()
	}
}

// run tries password on the paper id first, then on the others, until none is
// left that was not tried, also of those that arrive meanwhile. Once it has
// opened a paper it answers with that, also when it is cut off.
func (s *Service) run(user, id int64, password string) (api.UnlockResponse, error) {
	ctx := s.Life
	resp := api.UnlockResponse{Opened: []int64{}}
	// Why each paper stayed locked, where that is not the password.
	failed := map[int64]error{}
	tried := map[int64]bool{}
	left, err := s.lockedFor(ctx, user)
	if err != nil {
		return api.UnlockResponse{}, err
	}
	left = append([]int64{id}, slices.DeleteFunc(left, func(o int64) bool { return o == id })...)
	for {
		n := len(tried)
		for _, o := range left {
			if tried[o] {
				continue
			}
			tried[o] = true
			err := s.typed(ctx, user, o, password)
			switch {
			case err == nil:
				resp.Opened = append(resp.Opened, o)
			case !errors.Is(err, pdf.ErrEncrypted):
				failed[o] = err
				slog.Warn("unlock: a paper could not be unlocked", "document", o, "err", err)
			}
		}
		if len(tried) == n {
			break
		}
		// Whatever cuts a try off fails this too: the program's end, rights lost, the database.
		now, err := s.lockedFor(ctx, user)
		if err != nil {
			if len(resp.Opened) == 0 {
				return api.UnlockResponse{}, err
			}
			slog.Warn("unlock: a try was cut off", "err", err)
			left = slices.DeleteFunc(left, func(o int64) bool { return slices.Contains(resp.Opened, o) })
			break
		}
		left = now
	}

	own := failed[id]
	resp.ThisStuck = errors.Is(own, pdf.ErrLockStays)
	resp.ThisFailed = own != nil && !resp.ThisStuck
	if resp.ThisFailed && len(resp.Opened) == 0 {
		return api.UnlockResponse{}, told(own)
	}
	// One gone meanwhile still counts, as whoever reads Stuck takes it to be in it.
	if own != nil && !slices.Contains(left, id) {
		left = append(left, id)
	}
	resp.Unlocked = slices.Contains(resp.Opened, id)
	resp.Left = len(left)
	for _, o := range left {
		if failed[o] != nil {
			resp.Stuck++
		}
	}
	return resp, nil
}

// lockedFor are the locked papers user may edit by now.
func (s *Service) lockedFor(ctx context.Context, user int64) ([]int64, error) {
	p, err := editor(ctx, s.DB.R, user)
	if err != nil {
		return nil, err
	}
	return s.Store.LockedPapers(ctx, p)
}

// told is the answer for err from the paper the password was typed on.
func told(err error) error {
	switch {
	case errors.Is(err, errMoved):
		return refusal("This paper changed while Archive tried the password. Open it again.")
	case errors.Is(err, pdf.ErrInvalid):
		return refusal("No password opens this file. Its lock is of another kind")
	case errors.Is(err, errRunning) || mayPass(err):
		return refusal("Archive could not read this file just now. Try again.")
	}
	return err
}

// Arrived tries the owner's remembered passwords on a locked PDF that is just
// coming in, and reports whether the paper now has the unlocked file.
func (s *Service) Arrived(ctx context.Context, id int64) (bool, error) {
	var sha, source string
	var owner int64
	// A paper read again has a "reread" entry. It is not coming in: whoever asked
	// for that must not open it with its owner's password.
	err := s.DB.R.QueryRowContext(ctx, `SELECT sha256, owner_id, source FROM documents d
		WHERE id = ? AND mime = 'application/pdf' AND status = 'processing' AND trashed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND h.field = 'reread')`, id).
		Scan(&sha, &owner, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// With the sender check off, nothing says that a mail is from its owner.
	if source == "email" {
		mail, err := s.Settings.Mail(ctx)
		if err != nil || !mail.RequireAuthenticated {
			return false, err
		}
	}
	passwords, err := s.remembered(ctx, s.DB.R, owner)
	if err != nil {
		return false, err
	}
	for _, pw := range passwords {
		c, err := s.copyOf(ctx, id, sha, pw.password)
		switch {
		case errors.Is(err, pdf.ErrEncrypted):
			continue
		case errors.Is(err, pdf.ErrLockStays) || errors.Is(err, pdf.ErrInvalid):
			slog.Warn("unlock: a remembered password fits and no copy came of it", "document", id, "err", err)
			return false, nil
		case err != nil:
			return false, err
		}
		err = s.swapArrived(ctx, id, owner, sha, pw.id, c)
		if errors.Is(err, errMoved) {
			return false, nil
		}
		return err == nil, err
	}
	return false, nil
}
