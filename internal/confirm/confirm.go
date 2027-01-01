// Package confirm emails a user what became of each message they sent to the
// inbox.
package confirm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/tunnel"
)

const (
	every = 10 * time.Second
	// afterFailure is the wait after a failure that would meet every row, so
	// that a refused login is not tried again at once for the next one.
	afterFailure = time.Minute
	// attemptTimeout bounds one attempt, the whole conversation included.
	attemptTimeout = time.Minute

	noPublicAddress = "Archive's public address is not set."
)

// delays are the waits before the second and later tries; after the last try
// the email is given up.
var delays = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// Service sends the confirmations. All fields except Health are required.
type Service struct {
	DB       *db.DB
	Settings *settings.Store
	Secrets  *secrets.Store
	// Auth gives what the recipient may see.
	Auth   *auth.Service
	Health *health.Registry
	Now    func() time.Time

	dialer tunnel.Dialer
	mu     sync.Mutex // guards wake
	wake   chan struct{}
	// gone holds the refs of rows whose email went but which could not be
	// removed, each with whether the server said it took it. Only pass touches it.
	gone map[string]bool
}

func (s *Service) wakeCh() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

// Run sends what is due until ctx ends.
func (s *Service) Run(ctx context.Context) {
	for {
		wait := every
		if s.pass(ctx) {
			wait = afterFailure
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.wakeCh():
		case <-t.C:
		}
		t.Stop()
	}
}

// Problem returns what last kept a confirmation from being sent and when, or ""
// when nothing does.
func (s *Service) Problem(ctx context.Context) (message string, at time.Time, err error) {
	var unix int64
	err = s.DB.R.QueryRowContext(ctx, `SELECT message, at FROM confirmation_problem WHERE id = 1`).Scan(&message, &unix)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return message, time.Unix(unix, 0).UTC(), nil
}

// Retry makes every waiting row due now, as after the settings were saved.
func (s *Service) Retry(ctx context.Context) error {
	err := s.exec(ctx, `UPDATE confirmations SET next_at = 0`)
	s.updateHealth(ctx)
	select {
	case s.wakeCh() <- struct{}{}:
	default:
	}
	return err
}

// Test sends a test email to to with cfg. A nil password means the saved one,
// which only the server it was saved for is sent. A *Failure carries a
// sentence for the person.
func (s *Service) Test(ctx context.Context, cfg settings.Confirmations, password *string, to string) error {
	if cfg.Host == "" || cfg.From == "" {
		return &Failure{Message: "Fill in the server and the address first."}
	}
	var pw string
	switch {
	case password != nil:
		pw = *password
	case cfg.Username != "":
		var err error
		if pw, err = s.savedPassword(ctx, cfg.Host); err != nil {
			return err
		}
	}
	now := s.Now()
	m := email{
		to: to, ref: "test " + now.Format(time.RFC3339Nano), date: now,
		letter: letter.Letter{Subject: "Test from Archive", Text: "This is a test from Archive. Confirmation emails will come from this address.\n"},
	}
	if err := s.send(ctx, cfg, pw, m); err != nil {
		return err
	}
	saved, err := s.Settings.Confirmations(ctx)
	if err != nil {
		return err
	}
	saved.On = cfg.On
	if password != nil || saved != cfg {
		return nil
	}
	if err := s.exec(ctx, `DELETE FROM confirmation_problem`); err != nil {
		return err
	}
	return s.Retry(ctx)
}

func (s *Service) savedPassword(ctx context.Context, host string) (string, error) {
	pw, err := s.Secrets.Use(ctx, secrets.SMTPPassword, host)
	if errors.Is(err, secrets.ErrNeedsReentry) || errors.Is(err, secrets.ErrHostMismatch) {
		return "", &Failure{Message: "Enter the password again."}
	}
	return pw, err
}

func (s *Service) exec(ctx context.Context, query string, args ...any) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	})
}

type row struct {
	id                  int64
	ref                 string
	user                int64
	subject, inbox, raw string
	at                  int64
	attempts            int
}

// pass deals with every row that is due. It reports true when it stopped at a
// failure that would meet the other rows too.
func (s *Service) pass(ctx context.Context) (stopped bool) {
	defer s.updateHealth(ctx)
	due, err := s.due(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("reading confirmations failed", "err", err)
		}
		return false
	}
	for _, r := range due {
		err := s.deliver(ctx, r)
		if ctx.Err() != nil {
			// An app that stops is no failed try.
			return false
		}
		var f *Failure
		switch {
		case err == nil:
		case errors.As(err, &f):
			why := f.Message
			if f.oneRecipient {
				why = "The server refused this recipient." // the sentence may hold the address
			}
			slog.Warn("confirmation email not sent", "why", why, "step", f.step, "code", f.code, "try", r.attempts+1)
			if err := s.failed(ctx, r, f); err != nil {
				slog.Warn("recording a failed confirmation failed", "err", err)
				return true
			}
			if !f.oneRecipient {
				return true
			}
		default:
			slog.Warn("confirmation failed", "err", err)
		}
	}
	return false
}

func (s *Service) due(ctx context.Context) ([]row, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, ref, user_id, subject, inbox_addr, files, at, attempts
		FROM confirmations WHERE next_at <= ? ORDER BY id`, s.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.ref, &r.user, &r.subject, &r.inbox, &r.raw, &r.at, &r.attempts); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// nextTry is when the row is due again if its try numbered tries comes to
// nothing. The last try has no successor, but its row must not be due at once.
func (s *Service) nextTry(tries int) int64 {
	return s.Now().Add(delays[min(tries, len(delays))-1]).Unix()
}

// setTry writes how often the row has been tried and when it is due.
func (s *Service) setTry(ctx context.Context, id int64, tries int, next int64) error {
	return s.exec(ctx, `UPDATE confirmations SET attempts = ?, next_at = ? WHERE id = ?`, tries, next, id)
}

func (s *Service) failed(ctx context.Context, r row, f *Failure) error {
	now := s.Now()
	tries := r.attempts + 1
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if tries > len(delays) {
			_, err = tx.ExecContext(ctx, `DELETE FROM confirmations WHERE id = ?`, r.id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE confirmations SET attempts = ?, next_at = ? WHERE id = ?`,
				tries, s.nextTry(tries), r.id)
		}
		if err != nil {
			return err
		}
		// Shown from a second failure on; once shown, the latest one is what is said.
		_, err = tx.ExecContext(ctx, `INSERT INTO confirmation_problem (id, at, message)
			SELECT 1, ?, ? WHERE ? OR EXISTS (SELECT 1 FROM confirmation_problem)
			ON CONFLICT(id) DO UPDATE SET at = excluded.at, message = excluded.message`,
			now.Unix(), f.Message, tries >= 2)
		return err
	})
}

// deliver sends the email of one row, or drops the row when none is to be sent,
// or leaves it while a document is still being read.
func (s *Service) deliver(ctx context.Context, r row) error {
	if answered, ok := s.gone[r.ref]; ok {
		return s.remove(ctx, r, answered)
	}
	// Every try was made, yet the row stayed.
	if r.attempts > len(delays) {
		return s.drop(ctx, r.id)
	}
	p, err := s.Auth.PrincipalFor(ctx, r.user)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		return s.drop(ctx, r.id)
	}
	if err != nil {
		return err
	}
	var files []letter.File
	if err := json.Unmarshal([]byte(r.raw), &files); err != nil {
		return err
	}
	entries, wait, err := s.entries(ctx, p, files)
	switch {
	case err != nil || wait:
		return err
	case len(files) > 0 && len(entries) == 0:
		return s.drop(ctx, r.id)
	}

	cfg, public, ok, err := s.Settings.ConfirmationsReady(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return s.drop(ctx, r.id)
	}
	// Read now, as it is sent: nothing from the message decides who is written to.
	var to string
	if err := s.DB.R.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, r.user).Scan(&to); err != nil {
		return err
	}
	inbox, err := s.Settings.Mail(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(inbox.AcceptAddresses, func(a string) bool { return strings.EqualFold(strings.TrimSpace(a), to) }) {
		return s.drop(ctx, r.id)
	}

	var pw string
	if cfg.Username != "" {
		if pw, err = s.savedPassword(ctx, cfg.Host); err != nil {
			return err
		}
	}
	m := email{
		to: to, ref: r.ref + " " + time.Unix(r.at, 0).UTC().Format(time.RFC3339), date: s.Now(),
		letter: letter.Compose(entries, r.subject, r.inbox, public),
	}
	// Written down before it goes, so that a database that takes no writes
	// cannot have it sent again and again.
	if err := s.setTry(ctx, r.id, r.attempts+1, s.nextTry(r.attempts+1)); err != nil {
		return err
	}
	answered := true
	if err := s.send(ctx, cfg, pw, m); err != nil {
		var f *Failure
		if !errors.As(err, &f) || !f.unanswered {
			// An app that stops is no failed try.
			if ctx.Err() != nil {
				return s.setTry(context.WithoutCancel(ctx), r.id, r.attempts, 0)
			}
			return err
		}
		answered = false
		slog.Warn("confirmation email taken as sent: the server gave no answer", "try", r.attempts+1)
	}
	// It has gone: an app stopping now must not send it again.
	return s.remove(context.WithoutCancel(ctx), r, answered)
}

// remove takes away the row of an email that went, and, where the server said it
// took it, the problem too.
func (s *Service) remove(ctx context.Context, r row, answered bool) error {
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM confirmations WHERE id = ?`, r.id); err != nil {
			return err
		}
		if !answered {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM confirmation_problem`)
		return err
	})
	if err != nil {
		if s.gone == nil {
			s.gone = map[string]bool{}
		}
		s.gone[r.ref] = answered
		return err
	}
	delete(s.gone, r.ref)
	return nil
}

func (s *Service) drop(ctx context.Context, id int64) error {
	return s.exec(ctx, `DELETE FROM confirmations WHERE id = ?`, id)
}

// entries turns a message's files into the lines of its email, leaving out
// documents a person trashed or deleted since. A scan Archive didn't keep leads
// to the one it kept. wait says that one is still being read.
func (s *Service) entries(ctx context.Context, p authz.Principal, files []letter.File) (entries []letter.Entry, wait bool, err error) {
	visible, args := authz.Visible(p, "d", authz.Live)
	for _, f := range files {
		e := letter.Entry{What: f.Was, Name: f.Name}
		if f.Document == 0 {
			entries = append(entries, e)
			continue
		}
		var status, reason, title, date, collection string
		var seen, held bool
		read := func(id int64) error {
			return s.DB.R.QueryRowContext(ctx, `SELECT d.status, d.reason, d.title, COALESCE(d.doc_date, ''), c.name, `+visible+`, `+query.Held("d")+`
				FROM documents d JOIN collections c ON c.id = d.collection_id WHERE d.id = ? AND d.trashed_at IS NULL`,
				append(slices.Clone(args), id)...).Scan(&status, &reason, &title, &date, &collection, &seen, &held)
		}
		doc, dropped := f.Document, false
		err := read(doc)
		if errors.Is(err, sql.ErrNoRows) {
			var kept int64
			if dropped, kept, err = store.DroppedByArchive(ctx, s.DB, p, doc); err != nil {
				return nil, false, err
			}
			if !dropped {
				continue
			}
			// Where the kept scan is not theirs to see, or is gone, nothing tells of it.
			if kept == 0 {
				e.What = letter.Filed
				entries = append(entries, e)
				continue
			}
			doc, e.What = kept, letter.Already
			err = read(doc)
		}
		if err != nil {
			return nil, false, err
		}
		if status == "processing" || status == "needs_look" && reason == store.ReasonProviderDown {
			return nil, true, nil
		}
		// A paper that waits for an answer is told as filed, under the name it came
		// with: the sender of the message learns nothing of the question.
		if held {
			if dropped {
				e.What = letter.Filed
			}
			entries = append(entries, e)
			continue
		}
		if status == "needs_look" {
			e.NeedsLook = true
			if fault := letter.Fault(reason); fault != "" {
				e.What = fault
			}
		}
		if seen && p.Has(authz.View) {
			switch e.What {
			case letter.Filed, letter.Already:
				e.Document, e.Date, e.Collection = doc, date, collection
				if title != "" {
					e.Name = title
				}
			case letter.Locked:
				e.Document = doc
			}
		}
		entries = append(entries, e)
	}
	return entries, false, nil
}

func (s *Service) updateHealth(ctx context.Context) {
	if s.Health == nil {
		return
	}
	cfg, err := s.Settings.Confirmations(ctx)
	if err != nil {
		return
	}
	if !cfg.On {
		s.Health.Forget(health.Confirmations)
		return
	}
	public, err := s.Settings.PublicURL(ctx)
	if err != nil {
		return
	}
	problem, at, err := s.Problem(ctx)
	if err != nil {
		return
	}
	// Once every waiting email is given up nothing is tried again, and the
	// problem stays: the date tells an old one from a fault of today.
	if problem != "" {
		problem += " Last failed on " + at.Format("2 January 2006") + "."
	}
	if public == "" {
		problem = noPublicAddress
	}
	s.Health.Set(health.Confirmations, problem == "", problem)
}
