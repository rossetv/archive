// Package files stores uploaded originals, derived images and the page-image
// cache on disk, addressed by SHA-256.
package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rossetv/archive/internal/limits"
)

// DefaultCacheBudget is the most disk the page-image cache may use.
const DefaultCacheBudget = 500 << 20

var (
	// ErrTooLarge is returned by Put when the input exceeds the size cap.
	ErrTooLarge = errors.New("files: file too large")
	// ErrNoSpace is returned by Put when the disk is too full to take a file.
	ErrNoSpace = errors.New("files: not enough disk space")
	// ErrOtherFile is returned by PutChecked when the input is not the file that was promised.
	ErrOtherFile = errors.New("files: not the promised file")
	// ErrInvalid is returned for a malformed sha, variant or page.
	ErrInvalid = errors.New("files: invalid name")

	shaRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	variantRe = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
	tmpPrefix = ".tmp-"
)

const (
	// tooOld is well past the longest an upload's temporary file is wanted.
	tooOld      = 17 * time.Minute
	tooOldEvery = 5 * time.Minute
)

// Store keeps files below root. The zero value is not usable; use New.
type Store struct {
	root        string
	CacheBudget int64
	// InUse reports whether the file may still be wanted, so that its pictures stay.
	InUse func(sha string) (bool, error)
	// cacheMu keeps cacheSize true, and a picture from landing after its file's were dropped.
	cacheMu   sync.Mutex
	cacheSize int64
	sized     bool
	blobMu    sync.Mutex // serialises Put's check-touch-rename with Quarantine's re-check-rename

	// FreeSpace gives the bytes a new file in dir may still take.
	FreeSpace func(dir string) (uint64, error)
	// FolderMustExist stops Put making the folder of originals, so that an upload cannot hide its loss.
	FolderMustExist bool

	rename     func(oldpath, newpath string) error // os.Rename; replaced in tests
	beforeMove func()                              // called before Quarantine takes blobMu; set in tests
}

// New returns a Store rooted at root.
func New(root string) *Store {
	return &Store{root: root, CacheBudget: DefaultCacheBudget, FreeSpace: diskFree, rename: os.Rename}
}

func diskFree(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	// Bsize is signed on linux and unsigned on darwin.
	return freeBytes(st.Blocks, st.Bavail, uint64(st.Bsize), fragmentSize(&st)) //nolint:gosec,unconvert // a block size is never negative
}

// freeBytes turns block counts into bytes. Linux counts them in frsize, which a
// shared folder can report far smaller than bsize.
func freeBytes(total, avail, bsize, frsize uint64) (uint64, error) {
	if total == 0 {
		return 0, errors.New("files: the filesystem reports no blocks")
	}
	if frsize == 0 {
		frsize = bsize
	}
	return avail * frsize, nil
}

func checkSHA(sha string) error {
	if !shaRe.MatchString(sha) {
		return fmt.Errorf("%w: sha", ErrInvalid)
	}
	return nil
}

// Path returns where the blob with this sha lives.
func (s *Store) Path(sha string) (string, error) {
	if err := checkSHA(sha); err != nil {
		return "", err
	}
	return filepath.Join(s.root, "files", sha[:2], sha), nil
}

// Put streams r to disk, hashing as it copies, and returns the SHA-256 and
// size. Input over max bytes fails with ErrTooLarge and leaves nothing behind.
// A disk without room for max bytes, or one that fills while writing, fails with ErrNoSpace.
// A blob that already exists is kept, and touched so a sweep does not take it before its row exists.
func (s *Store) Put(ctx context.Context, r io.Reader, max int64) (sha string, size int64, err error) {
	return s.PutChecked(ctx, r, max, 0, "", nil)
}

// PutChecked is Put for a file promised beforehand. With a wantSize or a wantSHA,
// both must be given, and input of another size or SHA-256 fails with ErrOtherFile,
// leaving nothing behind. beforeRename, when set, is told the SHA-256 of a new file
// before it takes its place; an error from it stops that.
func (s *Store) PutChecked(ctx context.Context, r io.Reader, max, wantSize int64, wantSHA string, beforeRename func(sha string) error) (sha string, size int64, err error) {
	promised := wantSize != 0 || wantSHA != ""
	if promised && (wantSize <= 0 || !shaRe.MatchString(wantSHA)) {
		return "", 0, fmt.Errorf("%w: promise", ErrInvalid)
	}
	dir := filepath.Join(s.root, "files")
	if !s.FolderMustExist {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", 0, noSpace(err)
		}
	}
	// Free space that cannot be read does not stop an upload.
	if free, ferr := s.FreeSpace(dir); ferr == nil && free < uint64(limits.MinFreeDiskBytes+max) { //nolint:gosec // both are positive
		return "", 0, ErrNoSpace
	}
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return "", 0, noSpace(err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
			err = noSpace(err)
		}
	}()

	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(tmp, h), io.LimitReader(&ctxReader{ctx, r}, max+1))
	if err != nil {
		return "", 0, err
	}
	if size > max {
		return "", 0, ErrTooLarge
	}
	sha = hex.EncodeToString(h.Sum(nil))
	if promised && (size != wantSize || sha != wantSHA) {
		return "", 0, ErrOtherFile
	}
	if err = tmp.Sync(); err != nil {
		return "", 0, err
	}
	if err = tmp.Close(); err != nil {
		return "", 0, err
	}
	dst, _ := s.Path(sha)
	// Outside blobMu, which it could hold for long. A blob already here is left to the caller.
	if beforeRename != nil {
		if _, statErr := os.Lstat(dst); statErr != nil {
			if err = beforeRename(sha); err != nil {
				return "", 0, err
			}
		}
	}
	s.blobMu.Lock()
	if _, statErr := os.Lstat(dst); statErr == nil {
		now := time.Now()
		cerr := os.Chtimes(dst, now, now)
		if cerr == nil {
			s.blobMu.Unlock()
			_ = os.Remove(tmp.Name())
			return sha, size, nil
		}
		// Swept between the check and the touch: store the copy just written.
		if !errors.Is(cerr, fs.ErrNotExist) {
			s.blobMu.Unlock()
			err = cerr
			return "", 0, err
		}
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0o750); err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	s.blobMu.Unlock()
	if err != nil {
		return "", 0, err
	}
	// Outside the lock: the fresh mtime already protects the blob from a sweep.
	syncDir(filepath.Dir(dst))
	return sha, size, nil
}

// noSpace names a full disk or quota as ErrNoSpace.
func noSpace(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return fmt.Errorf("%w: %w", ErrNoSpace, err)
	}
	return err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil { //nolint:gosec // inside root
		_ = d.Sync()
		_ = d.Close()
	}
}

// Open opens a stored blob.
func (s *Store) Open(sha string) (*os.File, error) {
	p, err := s.Path(sha)
	if err != nil {
		return nil, err
	}
	return os.Open(p) //nolint:gosec // path built from a validated sha
}

func (s *Store) derivedPath(sha, variant string) (string, error) {
	if err := checkSHA(sha); err != nil {
		return "", err
	}
	if !variantRe.MatchString(variant) {
		return "", fmt.Errorf("%w: variant", ErrInvalid)
	}
	return filepath.Join(s.root, "derived", sha+"."+variant+".jpg"), nil
}

// PutDerived stores a derived JPEG of the blob sha, replacing any earlier one.
func (s *Store) PutDerived(sha, variant string, data []byte) error {
	p, err := s.derivedPath(sha, variant)
	if err != nil {
		return err
	}
	return writeAtomic(p, data)
}

// RemoveDerived removes a derived file of the blob sha, if it is there.
func (s *Store) RemoveDerived(sha, variant string) error {
	p, err := s.derivedPath(sha, variant)
	if err != nil {
		return err
	}
	if err := os.Remove(p); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// OpenDerived opens a derived JPEG of the blob sha.
func (s *Store) OpenDerived(sha, variant string) (*os.File, error) {
	p, err := s.derivedPath(sha, variant)
	if err != nil {
		return nil, err
	}
	return os.Open(p) //nolint:gosec // path built from validated parts
}

func writeAtomic(p string, data []byte) error {
	return writeThen(filepath.Dir(p), data, func(tmp string) error { return os.Rename(tmp, p) })
}

// writeThen writes data to a temporary file in dir and hands it to place.
func writeThen(dir string, data []byte, place func(tmp string) error) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = place(tmp.Name())
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func (s *Store) cachePath(docSHA string, page int, variant string) (string, error) {
	if err := checkSHA(docSHA); err != nil {
		return "", err
	}
	if page < 0 {
		return "", fmt.Errorf("%w: page", ErrInvalid)
	}
	if variant == "" {
		// Not <page>.jpg: a cache may still hold pages drawn blank under that name.
		variant = "plain"
	}
	if !variantRe.MatchString(variant) {
		return "", fmt.Errorf("%w: variant", ErrInvalid)
	}
	return filepath.Join(s.root, "cache", docSHA, fmt.Sprintf("%d-%s.jpg", page, variant)), nil
}

// CachePage stores a rendered page image and keeps the cache to its budget. A
// variant keeps another rendering of the page beside the plain one. A page of a
// file nothing uses any more is not stored.
func (s *Store) CachePage(docSHA string, page int, variant string, data []byte) error {
	p, err := s.cachePath(docSHA, page, variant)
	if err != nil {
		return err
	}
	// The temporary file is outside the file's folder, which DropPictures may remove meanwhile.
	return writeThen(filepath.Join(s.root, "cache"), data, func(tmp string) error {
		s.cacheMu.Lock()
		defer s.cacheMu.Unlock()
		if s.InUse != nil {
			if in, err := s.InUse(docSHA); err != nil {
				return err
			} else if !in {
				return os.Remove(tmp)
			}
		}
		var replaced int64
		if info, err := os.Lstat(p); err == nil {
			replaced = info.Size()
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			return err
		}
		if err := os.Rename(tmp, p); err != nil {
			return err
		}
		s.cacheSize += int64(len(data)) - replaced
		if !s.sized || s.cacheSize > s.CacheBudget {
			s.prune()
		}
		return nil
	})
}

// OpenCachedPage opens a cached page image and marks it recently used.
func (s *Store) OpenCachedPage(docSHA string, page int, variant string) (*os.File, error) {
	p, err := s.cachePath(docSHA, page, variant)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p) //nolint:gosec // path built from validated parts
	if err != nil {
		return nil, err
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return f, nil
}

// prune counts the cache and, over budget, trims it, oldest first. cacheMu is held.
func (s *Store) prune() {
	type ent struct {
		path string
		size int64
		mod  time.Time
	}
	var all []ent
	var total int64
	_ = filepath.WalkDir(filepath.Join(s.root, "cache"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), tmpPrefix) {
			return nil //nolint:nilerr // best effort
		}
		if info, err := d.Info(); err == nil {
			all = append(all, ent{p, info.Size(), info.ModTime()})
			total += info.Size()
		}
		return nil
	})
	sort.Slice(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	target := s.CacheBudget
	if total > target {
		target -= target / 10 // room to grow, so the next picture does not walk again
	}
	for _, e := range all {
		if total <= target {
			break
		}
		if os.Remove(e.path) == nil {
			total -= e.size
			_ = os.Remove(filepath.Dir(e.path)) // only succeeds when empty
		}
	}
	s.cacheSize, s.sized = total, true
}

// DropPictures removes the cached page pictures and the derived files of files
// nothing uses any more.
func (s *Store) DropPictures() error {
	if s.InUse == nil {
		return nil
	}
	derived, err := s.pictured()
	errs := []error{err}
	for sha, paths := range derived {
		errs = append(errs, s.dropPicturesOf(sha, paths))
	}
	return errors.Join(errs...)
}

// pictured lists the shas that have pictures, each with its derived files.
func (s *Store) pictured() (map[string][]string, error) {
	// Locked, so a picture whose in-use check has passed has landed before the listing.
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	found := map[string][]string{}
	cached, cerr := os.ReadDir(filepath.Join(s.root, "cache"))
	for _, e := range cached {
		if e.IsDir() && shaRe.MatchString(e.Name()) {
			found[e.Name()] = nil
		}
	}
	derived, derr := os.ReadDir(filepath.Join(s.root, "derived"))
	for _, e := range derived {
		if sha, _, _ := strings.Cut(e.Name(), "."); e.Type().IsRegular() && shaRe.MatchString(sha) {
			found[sha] = append(found[sha], filepath.Join(s.root, "derived", e.Name()))
		}
	}
	for _, err := range []error{cerr, derr} {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return found, err
		}
	}
	return found, nil
}

func (s *Store) dropPicturesOf(sha string, derived []string) error {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if in, err := s.InUse(sha); err != nil || in {
		return err
	}
	var errs []error
	// Another drop may have been here first: what is already gone is no error.
	gone := func(err error) {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, p := range derived {
		gone(os.Remove(p))
	}
	dir := filepath.Join(s.root, "cache", sha)
	pictures, err := os.ReadDir(dir)
	gone(err)
	for _, p := range pictures {
		info, err := p.Info()
		if err == nil {
			err = os.Remove(filepath.Join(dir, p.Name()))
		}
		if err == nil {
			s.cacheSize -= info.Size()
		}
		gone(err)
	}
	gone(os.Remove(dir))
	return errors.Join(errs...)
}

// Sweep removes derived files that referenced reports false for and that are
// older than minAge, plus stale temporary files in files/, derived/ and cache/. For a
// derived file referenced is asked about the sha of the blob it was made from.
// It never removes an original under files/. Symlinks and anything not named
// like a store file are left alone.
func (s *Store) Sweep(ctx context.Context, referenced func(sha string) bool, minAge time.Duration) (removed int, err error) {
	cutoff := time.Now().Add(-minAge)
	for _, sub := range []string{"files", "derived", "cache"} {
		base := filepath.Join(s.root, sub)
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if !d.Type().IsRegular() { // directories descend, symlinks and specials are skipped
				return nil
			}
			info, err := d.Info()
			if err != nil || info.ModTime().After(cutoff) {
				return nil //nolint:nilerr // vanished or too young
			}
			name := d.Name()
			if !strings.HasPrefix(name, tmpPrefix) {
				sha, _, _ := strings.Cut(name, ".")
				if sub == "files" || !shaRe.MatchString(sha) || referenced(sha) {
					return nil
				}
			}
			if os.Remove(p) == nil { //nolint:gosec // regular file in the store; Remove never follows a final symlink
				removed++
			}
			return nil
		})
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// MindTemporaries removes the temporary files a stopped run left under files/, so
// it must be called before any upload can arrive. Then, until ctx ends, it logs
// once each temporary file directly in files/ that has grown too old.
func (s *Store) MindTemporaries(ctx context.Context) {
	s.temporaries(true, func(p string, _ fs.FileInfo) {
		if err := os.Remove(p); err != nil {
			slog.Warn("files: a temporary file could not be removed", "err", err)
		}
	})
	go func() {
		tick := time.NewTicker(tooOldEvery)
		defer tick.Stop()
		var seen map[string]bool
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				seen = s.logTooOld(now, seen)
			}
		}
	}()
}

// logTooOld logs each temporary file grown too old that is not in seen, and
// returns those that are too old now.
func (s *Store) logTooOld(now time.Time, seen map[string]bool) map[string]bool {
	old := map[string]bool{}
	// Uploads are written in files/ itself: the whole library need not be read each time.
	s.temporaries(false, func(p string, info fs.FileInfo) {
		if now.Sub(info.ModTime()) < tooOld {
			return
		}
		if !seen[p] {
			slog.Warn("waiting copy too old")
		}
		old[p] = true
	})
	return old
}

// temporaries calls fn for each temporary file in files/, and with deep in its
// folders too. What cannot be read is passed over.
func (s *Store) temporaries(deep bool, fn func(path string, info fs.FileInfo)) {
	top := filepath.Join(s.root, "files")
	_ = filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if !deep && d != nil && d.IsDir() && p != top {
			return fs.SkipDir
		}
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("files: temporary files could not be looked for", "err", err)
			}
			return nil
		}
		if d.Type().IsRegular() && strings.HasPrefix(d.Name(), tmpPrefix) {
			if info, err := d.Info(); err == nil {
				fn(p, info)
			}
		}
		return nil
	})
}

// Quarantine moves blobs that referenced reports false for, and that were last
// written or touched before cutoff, to destRoot/<ab>/<sha>, and returns how many
// it moved. Each file is re-checked under the lock Put holds, so a Put that
// re-uses a blob while this runs keeps it. A move across devices copies, syncs
// and then removes. Derived files, temporary files and symlinks are left alone.
// The moved file's mtime is set to the move time. Each move is logged at info
// level with the sha and the destination path.
func (s *Store) Quarantine(ctx context.Context, destRoot string, referenced func(sha string) (bool, error), cutoff time.Time) (moved int, err error) {
	err = filepath.WalkDir(filepath.Join(s.root, "files"), func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		sha := d.Name()
		if !d.Type().IsRegular() || !shaRe.MatchString(sha) {
			return nil
		}
		if info, err := d.Info(); err != nil || info.ModTime().After(cutoff) {
			return nil //nolint:nilerr // vanished or too young
		}
		if s.beforeMove != nil {
			s.beforeMove()
		}
		ok, err := s.quarantineOne(p, sha, filepath.Join(destRoot, sha[:2], sha), referenced, cutoff)
		if ok {
			moved++
		}
		return err
	})
	return moved, err
}

func (s *Store) quarantineOne(p, sha, to string, referenced func(string) (bool, error), cutoff time.Time) (bool, error) {
	s.blobMu.Lock()
	defer s.blobMu.Unlock()
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
		return false, nil //nolint:nilerr // vanished, replaced or touched by a Put since the walk saw it
	}
	if in, err := referenced(sha); err != nil || in {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		return false, err
	}
	if err := s.rename(p, to); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return false, err
		}
		if err := copyThenRemove(p, to); err != nil {
			return false, err
		}
	}
	slog.Info("moved unreferenced file to orphans", "sha", sha, "to", to)
	now := time.Now()
	return true, os.Chtimes(to, now, now)
}

// Reinstate moves a file that was set aside at from back to where the blob sha
// lives, and reports whether it did. Where the blob is already there, whole,
// the set-aside copy is removed.
func (s *Store) Reinstate(from, sha string) (bool, error) {
	to, err := s.Path(sha)
	if err != nil {
		return false, err
	}
	s.blobMu.Lock()
	defer s.blobMu.Unlock()
	have, err := os.Lstat(to)
	switch {
	case err == nil:
		old, err := os.Lstat(from)
		if err != nil || !have.Mode().IsRegular() || have.Size() != old.Size() {
			return false, err
		}
		return false, os.Remove(from)
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		return false, err
	}
	err = s.rename(from, to)
	if errors.Is(err, syscall.EXDEV) {
		err = copyThenRemove(from, to)
	}
	return err == nil, err
}

// copyThenRemove moves a file across devices: the copy is synced under a
// temporary name and renamed into place before the source goes.
func copyThenRemove(from, to string) (err error) {
	src, err := os.Open(from) //nolint:gosec // a regular file the caller just checked
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(to), tmpPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = io.Copy(tmp, src); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), to)
	}
	if err != nil {
		return err
	}
	syncDir(filepath.Dir(to))
	return os.Remove(from)
}
