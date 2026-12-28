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
	"github.com/rossetv/archive/internal/store"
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

// Attributes is what maintenance needs from the service that changes attributes.
type Attributes interface {
	Prune(ctx context.Context) (int64, error)
}

// Service runs maintenance. DB, Files and DataDir are required; a nil Auth,
// Mail, OAuth, Jobs, SecLog, Attributes or Reprocess skips the steps that need it.
type Service struct {
	DB       *db.DB
	Files    *files.Store
	Settings *settings.Store
	Auth     *auth.Service
	Mail     Mail
	OAuth    OAuth
	Jobs     *jobs.Queue
	SecLog   *seclog.Log
	// Attributes clears what was deleted too long ago to be undone.
	Attributes Attributes
	// Reprocess ends and forgets the reprocessings left too long.
	Reprocess interface {
		Prune(ctx context.Context) error
	}
	DataDir string
	Log     *slog.Logger
	Now     func() time.Time

	mu sync.Mutex
	// What the run under mu found: files no document knows, and whether it could look.
	unknown []string
	unsure  bool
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
	// Unknown counts the stored files no document or held message was ever recorded for.
	Unknown int `json:"unknown,omitempty"`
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
	s.unknown, s.unsure = nil, false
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
	res.Unknown = len(s.unknown)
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
	held, err := s.pinned(dir)
	if err != nil {
		return "", err
	}
	done := "wrote " + name
	_, err = os.Stat(dest)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if (keep || held[name]) && err == nil {
		done = "kept " + name
	} else if err := s.DB.Snapshot(ctx, dest); err != nil {
		return "", err
	}
	snaps, err := snapshotsIn(dir)
	if err != nil {
		return name, err
	}
	removed := 0
	for i := limits.SnapshotsKept; i < len(snaps); i++ {
		if held[snaps[i]] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, snaps[i])); err != nil {
			return name, err
		}
		removed++
	}
	return fmt.Sprintf("%s, removed %d old", done, removed), nil
}

// purgeTrash deletes for good what a person trashed before the retention, and
// what Claude trashed once the retention has passed since a person agreed.
// Without that agreement it stays, however old.
func (s *Service) purgeTrash(ctx context.Context) (string, error) {
	cutoff := s.now().Add(-limits.TrashRetention).Unix()
	total := 0
	for {
		n := 0
		err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			n = 0
			rows, err := tx.QueryContext(ctx, `SELECT id FROM documents
				WHERE trashed_at IS NOT NULL AND ((trashed_via_claude = 0 AND trashed_at < ?)
					OR (trashed_via_claude = 1 AND agreed_at IS NOT NULL AND agreed_at < ?))
				ORDER BY id LIMIT ?`, cutoff, cutoff, purgeBatch)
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

// unknownList names, under the data folder, the files the last clean-up could not account for.
const unknownList = "unknown-files.txt"

// sweepOrphans moves stored originals that were a document's or a held
// message's, and no longer are, into <data>/orphans/<ab>/<sha>, the layout of
// the blob folder, and deletes what has sat there for OrphanRetention. A file
// the database never knew, or one written since it was deleted, is left where it
// is and listed: after a restore of an older snapshot, or beside the wrong
// database, it may be a document's.
func (s *Service) sweepOrphans(ctx context.Context) (string, error) {
	started := s.now()
	referenced := func(sha string) (bool, error) { return store.FileInUse(ctx, s.DB.R, sha) }
	cleanableAt := func(sha string) (int64, bool, error) { return s.cleanableAt(ctx, sha) }
	keep := func(sha string) (bool, error) {
		if in, err := referenced(sha); err != nil || in {
			return in, err
		}
		at, recorded, err := cleanableAt(sha)
		if err != nil {
			return false, err
		}
		if recorded {
			path, err := s.Files.Path(sha)
			if err != nil {
				return false, err
			}
			info, err := os.Lstat(path)
			if err != nil || info.ModTime().Unix() <= at {
				return false, err
			}
		}
		s.unknown = append(s.unknown, "files/files/"+sha[:2]+"/"+sha)
		return true, nil
	}
	// The set-aside files go first, so that what a document needs is back whatever else fails.
	back, deleted, derr := s.tendOrphans(ctx, referenced, cleanableAt)
	moved, qerr := s.Files.Quarantine(ctx, filepath.Join(s.DataDir, orphansDir), keep, s.now().Add(-limits.OrphanMinAge))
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
	s.unsure = errors.Join(qerr, lookupErr) != nil
	lerr := s.listUnknown(started)
	// Last, when what a document needs is back and what was due is deleted.
	perr := s.Files.DropPictures()
	return fmt.Sprintf("moved %d files to orphans, brought %d back, deleted %d from orphans, removed %d derived or temporary files, left %d that no document knows", moved, back, deleted, n, len(s.unknown)),
		errors.Join(qerr, derr, err, lookupErr, lerr, perr)
}

// cleanableAt is when sha was last written or deleted here, and false if it never was.
func (s *Service) cleanableAt(ctx context.Context, sha string) (int64, bool, error) {
	var at int64
	err := s.DB.R.QueryRowContext(ctx, `SELECT at FROM cleanable_files WHERE sha256 = ?`, sha).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return at, err == nil, err
}

// KeepsPictures reports whether the page pictures of sha must stay: a document
// or held message has the file, or the database cannot say it deleted the file
// and it is still on disk, in place or set aside, so it may yet be a document's.
func (s *Service) KeepsPictures(sha string) (bool, error) {
	ctx := context.Background()
	if in, err := store.FileInUse(ctx, s.DB.R, sha); err != nil || in {
		return in, err
	}
	blob, err := s.Files.Path(sha)
	if err != nil {
		return false, err
	}
	at, recorded, err := s.cleanableAt(ctx, sha)
	if err != nil {
		return false, err
	}
	if recorded {
		// Written since it was deleted: kept, as the clean-up keeps the file.
		info, err := os.Lstat(blob)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil && info.ModTime().Unix() > at, err
	}
	for _, p := range []string{blob, filepath.Join(s.DataDir, orphansDir, sha[:2], sha)} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return err == nil, err
		}
	}
	return false, nil
}

// listUnknown writes down the files left alone, for whoever has to decide about them.
func (s *Service) listUnknown(started time.Time) error {
	path := filepath.Join(s.DataDir, unknownList)
	if len(s.unknown) == 0 {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	s.log().Warn("stored files that no document knows were left alone", "count", len(s.unknown), "list", unknownList)
	sort.Strings(s.unknown)
	if err := os.WriteFile(path, []byte(strings.Join(s.unknown, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	// Dated just before the run, so that a file written during it counts as newer than the list, even by whole seconds.
	before := started.Add(-time.Second)
	return os.Chtimes(path, before, before)
}

// tendOrphans brings back each set-aside file that is referenced again, as after
// putting the right database back, deletes those that are due and were this
// database's, and lists the rest. What it cannot handle does not stop the others.
func (s *Service) tendOrphans(ctx context.Context, referenced func(string) (bool, error), cleanableAt func(string) (int64, bool, error)) (back, deleted int, err error) {
	cutoff := s.now().Add(-OrphanRetention)
	failed := 0
	var first error
	fail := func(err error) {
		if failed++; first == nil {
			first = err
		}
	}
	tend := func(p string, d fs.DirEntry) error {
		sha := d.Name()
		if !blobRe.MatchString(sha) {
			return nil
		}
		rel := strings.TrimPrefix(p, s.DataDir+string(filepath.Separator))
		in, err := referenced(sha)
		if err != nil {
			return err
		}
		if in {
			moved, err := s.Files.Reinstate(p, sha)
			if moved {
				s.log().Info("set-aside file brought back", "path", rel)
				back++
			}
			return err
		}
		_, recorded, err := cleanableAt(sha)
		if err != nil {
			return err
		}
		if !recorded {
			s.unknown = append(s.unknown, filepath.ToSlash(rel))
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().After(cutoff) {
			return nil //nolint:nilerr // vanished or not yet due
		}
		if err := os.Remove(p); err != nil { //nolint:gosec // a regular file this walk found; Remove never follows a final symlink
			return err
		}
		s.log().Info("orphan file deleted after retention", "path", rel)
		deleted++
		return nil
	}
	err = filepath.WalkDir(filepath.Join(s.DataDir, orphansDir), func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			fail(err)
		case d.Type().IsRegular():
			if err := tend(p, d); err != nil {
				fail(err)
			}
		}
		return nil
	})
	if failed > 0 {
		err = errors.Join(err, fmt.Errorf("%d set-aside entries could not be handled, the first: %w", failed, first))
	}
	return back, deleted, err
}

// heldList names, beside the snapshots, those that were there when a hold began.
const heldList = "held-snapshots.txt"

// pinned returns the snapshots that must stay. While files are unaccounted for,
// the database may not be the one they belong to, so the snapshots from before
// are kept beside the newest. It is noted on disk, which outlasts the database.
func (s *Service) pinned(dir string) (map[string]bool, error) {
	path := filepath.Join(dir, heldList)
	if len(s.unknown) == 0 && !s.unsure {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		snaps, err := snapshotsIn(dir)
		if err != nil {
			return nil, err
		}
		b = []byte(strings.Join(snaps[:min(len(snaps), limits.SnapshotsKept)], "\n"))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	held := map[string]bool{}
	for _, name := range strings.Fields(string(b)) {
		held[name] = true
	}
	return held, nil
}

// snapshotsIn lists the snapshots in dir, newest first.
func snapshotsIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snaps []string
	for _, e := range entries {
		if snapshotRe.MatchString(e.Name()) {
			snaps = append(snaps, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(snaps)))
	return snaps, nil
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
	if s.Attributes != nil {
		do("attributes cleared", func() (int64, error) { return s.Attributes.Prune(ctx) })
	}
	if s.Reprocess != nil {
		do("reprocessings", func() (int64, error) { return 0, s.Reprocess.Prune(ctx) })
	}
	do("upgrade copies", func() (int64, error) { return s.pruneUpgradeCopies(now.Add(-limits.UpgradeCopyRetention)) })
	return strings.Join(parts, ", "), errors.Join(errs...)
}

var upgradeCopyRe = regexp.MustCompile(`^archive-before-attributes-\d{8}\.db$`)

// pruneUpgradeCopies removes the copies made before an upgrade that were written
// before cutoff, and returns how many went.
func (s *Service) pruneUpgradeCopies(cutoff time.Time) (int64, error) {
	dir := filepath.Join(s.DataDir, "backup")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var n int64
	for _, e := range entries {
		if !upgradeCopyRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return n, err
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}
