// Package maintenance runs the nightly housekeeping: the Trash purge, the
// orphan blob sweep, the pruning of expired rows and, last, a database snapshot
// that reflects all of it.
package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// KeyAt is the setting holding the local time of day, "HH:MM", of the run.
const KeyAt = "maintenance_at"

// KeyLast is the setting holding the Result of the last run.
const KeyLast = "maintenance_last"

const (
	defaultAt = "03:30"
	// jobsRetention is how long finished jobs stay for the activity view.
	jobsRetention = 7 * 24 * time.Hour
	// purgeBatch bounds one write transaction of the Trash purge.
	purgeBatch = 50
	// OrphanRetention is how long a file the sweep moved to orphans/ stays before it is deleted.
	OrphanRetention = 30 * 24 * time.Hour
	orphansDir      = "orphans"
)

// ErrBusy is returned by RunOnce while another run is in progress.
var ErrBusy = errors.New("maintenance: already running")

// Mail is what maintenance needs from the mail service.
type Mail interface {
	PruneHeld(ctx context.Context) error
}

// OAuth is what maintenance needs from the OAuth server.
type OAuth interface {
	Prune(ctx context.Context) error
}

// Service runs maintenance. DB, Files and DataDir are required; a nil Auth,
// Mail, OAuth, Jobs or SecLog skips the steps that need it.
type Service struct {
	DB       *db.DB
	Files    *files.Store
	Settings *settings.Store
	Auth     *auth.Service
	Mail     Mail
	OAuth    OAuth
	Jobs     *jobs.Queue
	SecLog   *seclog.Log
	DataDir  string
	Log      *slog.Logger
	Now      func() time.Time

	mu sync.Mutex
}

// Step is the outcome of one step.
type Step struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	Error  string `json:"error,omitempty"`
}

// Result is the outcome of one run, kept for the settings page.
type Result struct {
	At    time.Time `json:"at"`
	OK    bool      `json:"ok"`
	Steps []Step    `json:"steps"`
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Last returns the result of the last run, and false if there has been none.
func (s *Service) Last(ctx context.Context) (Result, bool, error) {
	var r Result
	if s.Settings == nil {
		return r, false, nil
	}
	ok, err := s.Settings.Get(ctx, KeyLast, &r)
	return r, ok, err
}

// RunOnce runs every step, each independent of the others' failures, and
// records the result. It returns ErrBusy if a run is already going.
func (s *Service) RunOnce(ctx context.Context) (Result, error) {
	return s.run(ctx, false)
}

// run is RunOnce; at start-up it leaves today's snapshot, if any, as it is.
func (s *Service) run(ctx context.Context, startUp bool) (Result, error) {
	if !s.mu.TryLock() {
		return Result{}, ErrBusy
	}
	defer s.mu.Unlock()

	type step struct {
		name string
		run  func(context.Context) (string, error)
	}
	steps := []step{
		{"trash", s.purgeTrash},
		{"orphans", s.sweepOrphans},
		{"snapshot", func(ctx context.Context) (string, error) { return s.snapshot(ctx, startUp) }},
		{"prune", s.prune},
	}
	res := Result{At: s.now().UTC(), OK: true}
	for _, st := range steps {
		detail, err := st.run(ctx)
		out := Step{Name: st.name, Detail: detail}
		if err != nil {
			out.Error = err.Error()
			res.OK = false
			s.log().Error("maintenance step failed", "step", st.name, "detail", detail, "err", err)
		} else {
			s.log().Info("maintenance step done", "step", st.name, "detail", detail)
		}
		res.Steps = append(res.Steps, out)
	}
	if s.Settings != nil {
		// A cancelled run still records itself, so the next start does not repeat it at once.
		if err := s.Settings.Put(context.WithoutCancel(ctx), KeyLast, res); err != nil {
			s.log().Error("maintenance: record result", "err", err)
			return res, err
		}
	}
	return res, nil
}

var snapshotRe = regexp.MustCompile(`^archive-\d{8}\.db$`)

// snapshot writes today's copy of the database and drops the oldest. With
// keep, an existing copy from today is not replaced: a restart after damage
// must not overwrite the good one.
func (s *Service) snapshot(ctx context.Context, keep bool) (string, error) {
	dir := filepath.Join(s.DataDir, "backup")
	name := "archive-" + s.now().Local().Format("20060102") + ".db"
	// A snapshot that died half-way leaves a .tmp and its journal under its own date, which no later run overwrites.
	stale, _ := filepath.Glob(filepath.Join(dir, "*.db.tmp*"))
	for _, p := range stale {
		_ = os.Remove(p)
	}
	dest := filepath.Join(dir, name)
	done := "wrote " + name
	_, err := os.Stat(dest)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if keep && err == nil {
		done = "kept " + name
	} else if err := s.DB.Snapshot(ctx, dest); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return name, err
	}
	var snaps []string
	for _, e := range entries {
		if snapshotRe.MatchString(e.Name()) {
			snaps = append(snaps, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(snaps)))
	removed := 0
	for i := limits.SnapshotsKept; i < len(snaps); i++ {
		if err := os.Remove(filepath.Join(dir, snaps[i])); err != nil {
			return name, err
		}
		removed++
	}
	return fmt.Sprintf("%s, removed %d old", done, removed), nil
}

// purgeTrash deletes for good what a person trashed before the retention.
// What Claude trashed waits for a person to empty the Trash.
func (s *Service) purgeTrash(ctx context.Context) (string, error) {
	cutoff := s.now().Add(-limits.TrashRetention).Unix()
	total := 0
	for {
		n := 0
		err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			n = 0
			rows, err := tx.QueryContext(ctx, `SELECT id FROM documents
				WHERE trashed_at IS NOT NULL AND trashed_at < ? AND trashed_via_claude = 0
				ORDER BY id LIMIT ?`, cutoff, purgeBatch)
			if err != nil {
				return err
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return err
				}
				ids = append(ids, id)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			for _, id := range ids {
				if err := search.Remove(ctx, tx, id); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, id); err != nil {
					return err
				}
			}
			n = len(ids)
			return nil
		})
		total += n
		if err != nil {
			return fmt.Sprintf("purged %d", total), err
		}
		if n < purgeBatch {
			break
		}
	}
	return fmt.Sprintf("purged %d", total), nil
}

var blobRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// checkMostAreKnown refuses a sweep that would take away most of the files
// held: that is far likelier the wrong database than that many dead files.
func (s *Service) checkMostAreKnown(ctx context.Context, referenced func(string) (bool, error), moveBefore time.Time) error {
	all, take := 0, 0
	count := func(dir string, takes func(name string, mod time.Time) (bool, error)) error {
		return filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || !d.Type().IsRegular() || !blobRe.MatchString(d.Name()) {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return nil //nolint:nilerr // vanished
			}
			yes, err := takes(d.Name(), info.ModTime())
			all++
			if yes {
				take++
			}
			return err
		})
	}
	err := count(filepath.Join(s.DataDir, "files", "files"), func(name string, mod time.Time) (bool, error) {
		if mod.After(moveBefore) {
			return false, nil
		}
		known, err := referenced(name)
		return !known, err
	})
	if err != nil {
		return err
	}
	deleteBefore := s.now().Add(-OrphanRetention)
	err = count(filepath.Join(s.DataDir, orphansDir), func(_ string, mod time.Time) (bool, error) {
		return !mod.After(deleteBefore), nil
	})
	if err != nil {
		return err
	}
	if take*2 > all {
		return fmt.Errorf("kept every file: the clean-up would have taken away %d of %d, which happens when archive.db is not the one these files belong to; check that before anything else", take, all)
	}
	return nil
}

// sweepOrphans moves stored originals no document or held message refers to
// into <data>/orphans/<ab>/<sha>, the layout of the blob folder, and deletes
// what has sat there for OrphanRetention. After a restore the files of newer
// documents are unreferenced, so they are kept for a while instead of deleted.
func (s *Service) sweepOrphans(ctx context.Context) (string, error) {
	referenced := func(sha string) (bool, error) {
		var one int
		err := s.DB.R.QueryRowContext(ctx, `SELECT 1 WHERE EXISTS (SELECT 1 FROM documents WHERE sha256 = ?)
			OR EXISTS (SELECT 1 FROM held_mail WHERE blob_sha256 = ?)`, sha, sha).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	moveBefore := s.now().Add(-limits.OrphanMinAge)
	if err := s.checkMostAreKnown(ctx, referenced, moveBefore); err != nil {
		return "nothing moved or deleted", err
	}
	moved, qerr := s.Files.Quarantine(ctx, filepath.Join(s.DataDir, orphansDir), referenced, moveBefore)
	deleted, derr := s.expireOrphans(ctx)
	// Derived files and stale temporary files can be rebuilt or are junk: they are deleted outright.
	var lookupErr error
	n, err := s.Files.Sweep(ctx, func(sha string) bool {
		in, err := referenced(sha)
		if err != nil {
			lookupErr = err
			return true // when unsure, keep the file
		}
		return in
	}, limits.OrphanMinAge)
	return fmt.Sprintf("moved %d files to orphans, deleted %d from orphans, removed %d derived or temporary files", moved, deleted, n),
		errors.Join(qerr, derr, err, lookupErr)
}

func (s *Service) expireOrphans(ctx context.Context) (int, error) {
	cutoff := s.now().Add(-OrphanRetention)
	deleted := 0
	err := filepath.WalkDir(filepath.Join(s.DataDir, orphansDir), func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().After(cutoff) {
			return nil //nolint:nilerr // vanished or not yet due
		}
		if err := os.Remove(p); err != nil { //nolint:gosec // a regular file this walk found; Remove never follows a final symlink
			return err
		}
		s.log().Info("orphan file deleted after retention", "path", strings.TrimPrefix(p, s.DataDir+string(filepath.Separator)))
		deleted++
		return nil
	})
	return deleted, err
}

// rereadRetention is how long a re-read left unfinished on a document that is no
// longer processing is kept for a Retry to resume.
const rereadRetention = 30 * 24 * time.Hour

// pruneRereads drops the staged pages of re-reads started before cutoff on
// documents that are not being processed, and returns how many re-reads went.
func (s *Service) pruneRereads(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		old := `SELECT r.document_id FROM reread r JOIN documents d ON d.id = r.document_id
			WHERE r.started_at <= ? AND d.status <> 'processing'`
		if _, err := tx.ExecContext(ctx, `DELETE FROM reread_pages WHERE document_id IN (`+old+`)`, cutoff.Unix()); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM reread WHERE document_id IN (`+old+`)`, cutoff.Unix())
		if err == nil {
			n, err = res.RowsAffected()
		}
		return err
	})
	return n, err
}

func (s *Service) prune(ctx context.Context) (string, error) {
	var parts []string
	var errs []error
	do := func(what string, f func() (int64, error)) {
		n, err := f()
		parts = append(parts, fmt.Sprintf("%s %d", what, n))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	exec := func(q string, args ...any) func() (int64, error) {
		return func() (int64, error) {
			res, err := s.DB.W.ExecContext(ctx, q, args...)
			if err != nil {
				return 0, err
			}
			return res.RowsAffected()
		}
	}
	now := s.now()
	if s.Auth != nil {
		do("sessions and links", func() (int64, error) { return s.Auth.Prune(ctx) })
	}
	if s.Mail != nil {
		do("held mail", func() (int64, error) {
			var before, after int64
			if err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM held_mail`).Scan(&before); err != nil {
				return 0, err
			}
			if err := s.Mail.PruneHeld(ctx); err != nil {
				return 0, err
			}
			err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM held_mail`).Scan(&after)
			return before - after, err
		})
	}
	if s.Jobs != nil {
		do("jobs", func() (int64, error) { return s.Jobs.PruneDone(ctx, jobsRetention) })
	}
	if s.SecLog != nil {
		do("security log", func() (int64, error) { return s.SecLog.Prune(ctx, now.Add(-limits.SecurityLogRetention)) })
	}
	// A used link may still be mid-upload: a failed ingest clears used_at, so only expiry decides.
	do("upload links", exec(`DELETE FROM upload_links WHERE expires_at <= ?`, now.Add(-24*time.Hour).Unix()))
	do("abandoned re-reads", func() (int64, error) { return s.pruneRereads(ctx, now.Add(-rereadRetention)) })
	if s.OAuth != nil {
		do("oauth", func() (int64, error) { return 0, s.OAuth.Prune(ctx) })
	}
	return strings.Join(parts, ", "), errors.Join(errs...)
}
