package unlock

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/store"
)

var (
	// errMoved: the paper or the password changed while the copy was made.
	errMoved   = errors.New("unlock: the paper is no longer as it was")
	errRunning = errors.New("unlock: a job of the paper is still running")
	// errStopped ends the engine's writing once nothing reads the copy.
	errStopped = errors.New("unlock: the copy is no longer read")
)

// unlocked is a stored, checked copy without the password.
type unlocked struct {
	sha, stamp string
	size       int64
}

// mayPass reports whether another try may do better.
func mayPass(err error) bool {
	return !errors.Is(err, pdf.ErrLockStays) && (errors.Is(err, pdf.ErrFailed) || errors.Is(err, pdf.ErrUnread))
}

func (s *Service) pages() engine {
	if s.engine != nil {
		return s.engine
	}
	return s.PDF
}

// editor is the user with the rights they have now, and ErrForbidden once they
// may no longer edit: a try can outlast the rights it began with.
func editor(ctx context.Context, q db.Queryer, user int64) (authz.Principal, error) {
	p, err := auth.PrincipalIn(ctx, q, user)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) || err == nil && !p.Has(authz.View|authz.Edit) {
		return p, store.ErrForbidden
	}
	return p, err
}

// typed unlocks one paper with the password user typed.
func (s *Service) typed(ctx context.Context, user, id int64, password string) error {
	if err := s.idle(ctx, id); err != nil {
		return err
	}
	p, err := editor(ctx, s.DB.R, user)
	if err != nil {
		return err
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	var sha string
	err = s.DB.R.QueryRowContext(ctx, "SELECT d.sha256 FROM documents d WHERE d.id = ? AND "+store.Locked("d")+" AND "+vis,
		append([]any{id}, args...)...).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return errMoved
	}
	if err != nil {
		return err
	}
	c, err := s.copyOf(ctx, id, sha, password)
	if err != nil {
		return err
	}
	return s.swapTyped(ctx, user, id, sha, password, c)
}

// idle waits for the paper to have no running job: nothing would be queued
// beside one of the same kind.
func (s *Service) idle(ctx context.Context, id int64) error {
	wait := s.runningWait
	if wait == 0 {
		wait = runningWait
	}
	const step = 50 * time.Millisecond
	for waited := time.Duration(0); ; waited += step {
		var running bool
		err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE document_id = ? AND state = 'running')`, id).Scan(&running)
		if err != nil || !running {
			return err
		}
		if waited >= wait {
			return errRunning
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(step):
		}
	}
}

// copyOf stores the file sha of the paper id without its password, and checks
// the copy. A failure that may pass is tried once more.
func (s *Service) copyOf(ctx context.Context, id int64, sha, password string) (unlocked, error) {
	c, err := s.copyOnce(ctx, id, sha, password)
	if mayPass(err) && ctx.Err() == nil {
		c, err = s.copyOnce(ctx, id, sha, password)
	}
	return c, err
}

func (s *Service) copyOnce(ctx context.Context, id int64, sha, password string) (c unlocked, err error) {
	path, err := s.Files.Path(sha)
	if err != nil {
		return c, err
	}
	first, _, err := s.store(ctx, path, password)
	if err != nil {
		return c, err
	}
	firstPath, err := s.Files.Path(first)
	if err != nil {
		return c, err
	}
	// The first copy still holds the old lock, which the password can be guessed
	// from. Nothing in it refers to the lock any more, so a copy of it has none.
	if c.sha, c.size, err = s.store(ctx, firstPath, ""); err != nil {
		return c, unopened(id, err)
	}
	if err := s.check(ctx, id, path, password, c.sha); err != nil {
		return c, err
	}
	// Before the transaction, as it reads the whole file.
	c.stamp = s.Ingest.Stamp(ctx, c.sha)
	return c, ctx.Err()
}

// store writes the copy among the stored files. A copy that fails part way
// leaves nothing.
func (s *Service) store(ctx context.Context, path, password string) (sha string, size int64, err error) {
	from, to := io.Pipe()
	written := make(chan error, 1)
	go func() {
		_, err := s.pages().Unlock(ctx, path, password, to)
		to.CloseWithError(err)
		written <- err
	}()
	mark := func(sha string) error { return ingest.MarkCleanable(ctx, s.DB, sha) }
	sha, size, err = s.Files.PutChecked(ctx, from, limits.MaxUnlockedBytes, 0, "", mark)
	from.CloseWithError(errStopped)
	// The engine's own error, unless it only says that nobody read on.
	if werr := <-written; werr != nil && !errors.Is(werr, errStopped) {
		return "", 0, werr
	}
	if err != nil {
		return "", 0, fmt.Errorf("unlock: store the copy: %w", err)
	}
	// Again, as ingest does: the file may have been there before this call.
	return sha, size, mark(sha)
}

// check holds the stored copy to the locked file: it opens without a password
// and every page shows what it showed. The locked file is deleted in time, so
// what the copy lacks would be lost.
func (s *Service) check(ctx context.Context, id int64, path, password, copySHA string) error {
	copyPath, err := s.Files.Path(copySHA)
	if err != nil {
		return err
	}
	locked, err := s.pages().Looks(ctx, path, password)
	if err != nil {
		return err
	}
	copied, err := s.pages().Looks(ctx, copyPath, "")
	if err != nil {
		return unopened(id, err)
	}
	if pdf.SameLooks(locked, copied) {
		return nil
	}
	page := 0 // none, where the number of pages differs
	for i := 0; page == 0 && len(locked) == len(copied) && i < len(locked); i++ {
		if !pdf.SameLooks(locked[i:i+1], copied[i:i+1]) {
			page = i + 1
		}
	}
	slog.Warn("unlock: the copy does not show what the locked file shows", "document", id, "page", page, "pages", len(locked), "copied", len(copied))
	return fmt.Errorf("%w: the copy is not the same", pdf.ErrLockStays)
}

// unopened is the error of opening a copy, which says nothing of the password
// or the locked file: a copy that will not open leaves the lock on.
func unopened(id int64, err error) error {
	if errors.Is(err, pdf.ErrEncrypted) || errors.Is(err, pdf.ErrInvalid) || errors.Is(err, pdf.ErrTooManyPages) {
		slog.Warn("unlock: the copy does not open", "document", id, "err", err)
		return fmt.Errorf("%w: the copy does not open", pdf.ErrLockStays)
	}
	return err
}

// swapTyped gives a locked paper user may still edit its unlocked copy,
// remembers the password for user and queues the reading, all or nothing.
func (s *Service) swapTyped(ctx context.Context, user, id int64, locked, password string, c unlocked) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		p, err := editor(ctx, tx, user)
		if err != nil {
			return err
		}
		vis, args := authz.Visible(p, "documents", authz.Live)
		cond := store.Locked("documents") + " AND " + vis +
			" AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = documents.id AND j.state = 'running')"
		if err := s.replace(ctx, tx, id, locked, c, cond, args); err != nil {
			return err
		}
		entry, err := s.remember(ctx, tx, user, password)
		if err != nil {
			return err
		}
		if err := s.note(ctx, tx, id, locked, entry); err != nil {
			return err
		}
		return s.ReadAfresh(ctx, tx, id)
	})
}

// swapArrived is swapTyped for a paper still being read, whose job goes on with
// the new file. The password must still be there: one removed meanwhile stays
// removed.
func (s *Service) swapArrived(ctx context.Context, id, owner int64, locked string, entry int64, c unlocked) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.replace(ctx, tx, id, locked, c, "status = 'processing' AND trashed_at IS NULL", nil); err != nil {
			return err
		}
		var there bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pdf_passwords WHERE id = ? AND user_id = ?)`, entry, owner).Scan(&there); err != nil {
			return err
		}
		if !there {
			return errMoved
		}
		return s.note(ctx, tx, id, locked, entry)
	})
}

// replace puts the copy in the place of the file locked, while cond holds.
func (s *Service) replace(ctx context.Context, tx *sql.Tx, id int64, locked string, c unlocked, cond string, args []any) error {
	//nolint:gosec // cond is made of constants and authz.Visible
	res, err := tx.ExecContext(ctx, `UPDATE documents SET sha256 = ?, size = ?, stamp_sha = NULLIF(?, ''), updated_at = ?
		WHERE id = ? AND sha256 = ? AND `+cond, append([]any{c.sha, c.size, c.stamp, s.Now().Unix(), id, locked}, args...)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(errMoved, err)
	}
	return nil
}

// note records which file the paper had and which password opened it.
func (s *Service) note(ctx context.Context, tx *sql.Tx, id int64, locked string, entry int64) error {
	now := s.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO unlocked_papers (document_id, locked_sha, password_id, at) VALUES (?, ?, ?, ?)`,
		id, locked, entry, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE pdf_passwords SET opened = opened + 1, last_opened_at = ? WHERE id = ?`, now, entry)
	return err
}
