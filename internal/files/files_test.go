package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var bg = context.Background()

func sumOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func leftovers(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestPutStoresAndDedupes(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	data := []byte("hello archive")
	sha, size, err := s.Put(bg, bytes.NewReader(data), 1<<20)
	if err != nil || sha != sumOf(data) || size != int64(len(data)) {
		t.Fatalf("put: %q %d %v", sha, size, err)
	}
	if _, _, err := s.Put(bg, bytes.NewReader(data), 1<<20); err != nil {
		t.Fatal(err)
	}
	f, err := s.Open(sha)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, data) {
		t.Error("content differs")
	}
	if n := len(leftovers(t, s.root)); n != 1 {
		t.Errorf("want one file after dedupe, got %v", leftovers(t, s.root))
	}
}

type failingReader struct{ n int }

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, errors.New("boom")
	}
	f.n--
	return copy(p, "xxxx"), nil
}

func TestPutLeavesNothingOnOversizeOrReadError(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	if _, _, err := s.Put(bg, strings.NewReader("0123456789"), 9); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
	if _, _, err := s.Put(bg, &failingReader{n: 3}, 1<<20); err == nil {
		t.Fatal("expected error")
	}
	if l := leftovers(t, s.root); len(l) != 0 {
		t.Errorf("partial files: %v", l)
	}
	if _, _, err := s.Put(bg, strings.NewReader("0123456789"), 10); err != nil {
		t.Errorf("exactly max must pass: %v", err)
	}
}

func TestInvalidNamesAreRefused(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	good := sumOf([]byte("x"))
	for _, bad := range []string{"", "../../etc/passwd", good[:63], strings.ToUpper(good), good + "/x"} {
		if _, err := s.Open(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("Open(%q): %v", bad, err)
		}
		if err := s.PutDerived(bad, "web", nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("PutDerived(%q): %v", bad, err)
		}
		if err := s.CachePage(bad, 1, "", nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("CachePage(%q): %v", bad, err)
		}
	}
	if err := s.PutDerived(good, "../x", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("variant traversal: %v", err)
	}
	if err := s.CachePage(good, -1, "", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("negative page: %v", err)
	}
}

func TestDerivedRoundTrip(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha := sumOf([]byte("a"))
	if err := s.PutDerived(sha, "ai", []byte("jpg")); err != nil {
		t.Fatal(err)
	}
	f, err := s.OpenDerived(sha, "ai")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, _ := io.ReadAll(f); string(b) != "jpg" {
		t.Errorf("got %q", b)
	}
}

func age(t *testing.T, p string, by time.Duration) {
	t.Helper()
	old := time.Now().Add(-by)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestSweepRemovesOrphanDerivedAndStaleTempOnly(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	put := func(content string, old bool) string {
		sha, _, err := s.Put(bg, strings.NewReader(content), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if old {
			p, _ := s.Path(sha)
			age(t, p, 48*time.Hour)
		}
		return sha
	}
	kept := put("referenced", true)
	young := put("young orphan", false)
	orphan := put("old orphan", true)
	// derived file of the orphan blob goes with it; one of the kept blob stays
	for _, sha := range []string{orphan, kept} {
		if err := s.PutDerived(sha, "ai", []byte("j")); err != nil {
			t.Fatal(err)
		}
		age(t, filepath.Join(s.root, "derived", sha+".ai.jpg"), 48*time.Hour)
	}
	stale := filepath.Join(s.root, "files", tmpPrefix+"stale")
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, stale, 48*time.Hour)

	n, err := s.Sweep(bg, func(sha string) bool { return sha == kept }, 24*time.Hour)
	if err != nil || n != 2 {
		t.Fatalf("removed %d, %v", n, err)
	}
	for _, sha := range []string{kept, young, orphan} {
		if f, err := s.Open(sha); err != nil {
			t.Errorf("%s removed", sha[:6])
		} else {
			f.Close()
		}
	}
	if _, err := s.OpenDerived(orphan, "ai"); err == nil {
		t.Error("orphan's derived file kept")
	}
	if f, err := s.OpenDerived(kept, "ai"); err != nil {
		t.Error("referenced derived removed")
	} else {
		f.Close()
	}
}

func TestSweepNeverDeletesAnOriginalUnderFiles(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha, _, err := s.Put(bg, strings.NewReader("unreferenced original"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.Path(sha)
	age(t, p, 48*time.Hour)
	if _, err := s.Sweep(bg, func(string) bool { return false }, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("original deleted by Sweep: %v", err)
	}
}

func TestSweepNeverFollowsSymlinks(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outside, sumOf([]byte("v")))
	if err := os.WriteFile(victim, []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, victim, 48*time.Hour)
	if err := os.MkdirAll(filepath.Join(s.root, "files"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.root, "files", "ab")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(s.root, "files", sumOf([]byte("w")))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sweep(bg, func(string) bool { return false }, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("file outside the root was removed: %v", err)
	}
}

func TestCachePrunesOldestOverBudget(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	s.CacheBudget = 25
	doc := sumOf([]byte("doc"))
	page := func(n int, by time.Duration) {
		if err := s.CachePage(doc, n, "", bytes.Repeat([]byte("x"), 10)); err != nil {
			t.Fatal(err)
		}
		p, _ := s.cachePath(doc, n, "")
		age(t, p, by)
	}
	page(1, 3*time.Hour)
	page(2, 2*time.Hour)
	// reading page 1 makes it the most recently used
	f, err := s.OpenCachedPage(doc, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := s.CachePage(doc, 3, "", bytes.Repeat([]byte("x"), 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenCachedPage(doc, 2, ""); err == nil {
		t.Error("least recently used page survived")
	}
	for _, n := range []int{1, 3} {
		f, err := s.OpenCachedPage(doc, n, "")
		if err != nil {
			t.Errorf("page %d pruned", n)
			continue
		}
		f.Close()
	}
}

// Versions that could draw a page blank kept it as <page>.jpg.
func TestAPageKeptUnderItsOldNameIsNotServedAndIsPruned(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	s.CacheBudget = 25
	doc := sumOf([]byte("doc"))
	old := filepath.Join(s.root, "cache", doc, "1.jpg")
	if err := errors.Join(os.MkdirAll(filepath.Dir(old), 0o750), os.WriteFile(old, []byte("blank page"), 0o600)); err != nil {
		t.Fatal(err)
	}
	age(t, old, time.Hour)
	if f, err := s.OpenCachedPage(doc, 1, ""); err == nil {
		f.Close()
		t.Error("the old page is still served")
	}
	for n := range 2 {
		if err := s.CachePage(doc, n+1, "", bytes.Repeat([]byte("x"), 10)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old page is still on disk: %v", err)
	}
}

func TestPutOfExistingOldBlobSurvivesSweep(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha, _, err := s.Put(bg, strings.NewReader("again"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.Path(sha)
	age(t, p, 48*time.Hour)
	if _, _, err := s.Put(bg, strings.NewReader("again"), 1<<20); err != nil {
		t.Fatal(err)
	}
	n, err := s.Sweep(bg, func(string) bool { return false }, time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("blob swept after re-put: %v", err)
	}
}

func putOld(t *testing.T, s *Store, content string) (sha, path string) {
	t.Helper()
	sha, _, err := s.Put(bg, strings.NewReader(content), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	path, _ = s.Path(sha)
	age(t, path, 48*time.Hour)
	return sha, path
}

func unreferenced(string) (bool, error) { return false, nil }

func TestQuarantineMovesOnlyOldUnreferencedBlobs(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	dest := t.TempDir()
	orphan, orphanPath := putOld(t, s, "orphan")
	keptSHA, keptPath := putOld(t, s, "kept")
	_, youngPath := putOld(t, s, "young")
	age(t, youngPath, 0)
	if err := s.PutDerived(orphan, "ai", []byte("d")); err != nil {
		t.Fatal(err)
	}
	derived := filepath.Join(s.root, "derived", orphan+".ai.jpg")
	age(t, derived, 48*time.Hour)
	n, err := s.Quarantine(bg, dest, func(sha string) (bool, error) { return sha == keptSHA, nil }, time.Now().Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("Quarantine = %d, %v", n, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, orphan[:2], orphan)); err != nil || string(b) != "orphan" {
		t.Fatalf("orphan not at <dest>/<ab>/<sha>: %v", err)
	}
	for _, p := range []string{keptPath, youngPath, derived} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was moved: %v", filepath.Base(p), err)
		}
	}
	if _, err := os.Stat(orphanPath); err == nil {
		t.Error("orphan still in the store")
	}
}

func TestQuarantineKeepsABlobThatAPutTouchesMidSweep(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	dest := t.TempDir()
	sha, p := putOld(t, s, "reused")
	s.beforeMove = func() {
		if _, _, err := s.Put(bg, strings.NewReader("reused"), 1<<20); err != nil {
			t.Error(err)
		}
	}
	n, err := s.Quarantine(bg, dest, unreferenced, time.Now().Add(-time.Hour))
	if err != nil || n != 0 {
		t.Fatalf("Quarantine = %d, %v", n, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("blob re-put during the sweep was moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, sha[:2], sha)); err == nil {
		t.Fatal("blob reached the destination")
	}
}

func TestQuarantineKeepsABlobReferencedAtTheLastMoment(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	_, p := putOld(t, s, "held")
	n, err := s.Quarantine(bg, t.TempDir(), func(string) (bool, error) { return true, nil }, time.Now().Add(-time.Hour))
	if _, serr := os.Stat(p); err != nil || n != 0 || serr != nil {
		t.Fatalf("n=%d err=%v stat=%v", n, err, serr)
	}
	boom := errors.New("lookup failed")
	n, err = s.Quarantine(bg, t.TempDir(), func(string) (bool, error) { return false, boom }, time.Now().Add(-time.Hour))
	if _, serr := os.Stat(p); !errors.Is(err, boom) || n != 0 || serr != nil {
		t.Fatalf("n=%d err=%v stat=%v", n, err, serr)
	}
}

func TestQuarantineCopiesAcrossDevices(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	dest := t.TempDir()
	sha, p := putOld(t, s, "far away")
	s.rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	n, err := s.Quarantine(bg, dest, unreferenced, time.Now().Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("Quarantine = %d, %v", n, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, sha[:2], sha)); err != nil || string(b) != "far away" {
		t.Fatalf("copy missing: %v", err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("source not removed")
	}
	if left := leftovers(t, dest); len(left) != 1 {
		t.Errorf("destination holds %v", left)
	}
}

// inUse makes s treat every file but the gone ones as still held by a document.
func inUse(s *Store, gone ...string) {
	s.InUse = func(sha string) (bool, error) { return !slices.Contains(gone, sha), nil }
}

func cached(s *Store, sha string, page int, variant string) bool {
	p, _ := s.cachePath(sha, page, variant)
	_, err := os.Stat(p)
	return err == nil
}

func TestDroppingPicturesTakesEverySizeOfAnUnusedFileOnly(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	gone, kept := sumOf([]byte("gone")), sumOf([]byte("kept"))
	for _, sha := range []string{gone, kept} {
		for _, variant := range []string{"", "view", "w400"} {
			if err := s.CachePage(sha, 1, variant, []byte("jpg")); err != nil {
				t.Fatal(err)
			}
		}
	}
	inUse(s, gone)
	if err := s.DropPictures(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "cache", gone)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pictures of the unused file remain: %v", err)
	}
	if !cached(s, kept, 1, "view") {
		t.Error("a picture of a file still in use went")
	}
}

func TestAPictureDrawnAfterItsFileWentIsNotKept(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha := sumOf([]byte("gone"))
	inUse(s, sha)
	if err := s.CachePage(sha, 1, "", []byte("jpg")); err != nil {
		t.Fatal(err)
	}
	if l := leftovers(t, s.root); len(l) != 0 {
		t.Errorf("left on disk: %v", l)
	}
}

// A file the store did not write itself shows whether a call walked the cache.
func TestTheCacheIsWalkedOnlyWhenItsRunningTotalPassesTheBudget(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	s.CacheBudget = 25
	doc, gone := sumOf([]byte("doc")), sumOf([]byte("gone"))
	write := func(sha string, page int) {
		t.Helper()
		if err := s.CachePage(sha, page, "", bytes.Repeat([]byte("x"), 10)); err != nil {
			t.Fatal(err)
		}
	}
	write(gone, 1)
	stray := filepath.Join(s.root, "cache", "stray")
	if err := os.WriteFile(stray, bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, stray, time.Hour)
	write(doc, 1)
	write(doc, 1) // replaced, not added
	inUse(s, gone)
	if err := s.DropPictures(); err != nil {
		t.Fatal(err)
	}
	write(doc, 2) // 20 again once the dropped one is off the total
	if _, err := os.Stat(stray); err != nil {
		t.Fatal("walked the cache while under budget")
	}
	write(doc, 3)
	if _, err := os.Stat(stray); err == nil {
		t.Error("over budget, yet nothing was pruned")
	}
}

func TestAPictureLandingWhileTheCacheIsBeingDroppedDoesNotSurvive(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha := sumOf([]byte("gone"))
	asked, answer := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	// The first answer was true when it was asked: the document goes while it is on its way.
	s.InUse = func(string) (bool, error) {
		if calls.Add(1) > 1 {
			return false, nil
		}
		close(asked)
		<-answer
		return true, nil
	}
	stored, dropped := make(chan error, 1), make(chan error, 1)
	go func() { stored <- s.CachePage(sha, 1, "", []byte("jpg")) }()
	<-asked
	go func() { dropped <- s.DropPictures() }()
	var early bool
	select {
	case err := <-dropped:
		early = true
		dropped <- err
	case <-time.After(100 * time.Millisecond):
	}
	close(answer)
	if err := errors.Join(<-stored, <-dropped); err != nil {
		t.Fatal(err)
	}
	if cached(s, sha, 1, "") {
		t.Errorf("the picture survived (drop finished before it landed: %v)", early)
	}
}

func TestPicturesAnotherDropHasTakenAreNotAnError(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha := sumOf([]byte("gone"))
	if err := s.CachePage(sha, 1, "", []byte("jpg")); err != nil {
		t.Fatal(err)
	}
	s.InUse = func(string) (bool, error) {
		return false, os.RemoveAll(filepath.Join(s.root, "cache", sha))
	}
	if err := s.DropPictures(); err != nil {
		t.Error(err)
	}
}

func TestAPictureThatCannotBeRemovedStaysInTheTotal(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha := sumOf([]byte("gone"))
	if err := s.CachePage(sha, 1, "", []byte("jpg")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.root, "cache", sha)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o750) })
	inUse(s, sha)
	if err := s.DropPictures(); err == nil {
		t.Skip("this user removes from a read-only folder")
	}
	if s.cacheSize != 3 {
		t.Errorf("total %d, want the 3 bytes still on disk", s.cacheSize)
	}
}

func TestDroppingPicturesTakesTheThumbnailAndNeverTheOriginal(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	var shas []string
	for _, body := range []string{"gone", "kept"} {
		sha, _, err := s.Put(bg, strings.NewReader(body), 100)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.PutDerived(sha, "thumb", []byte("jpg")); err != nil {
			t.Fatal(err)
		}
		shas = append(shas, sha)
	}
	inUse(s, shas[0])
	if err := s.DropPictures(); err != nil {
		t.Fatal(err)
	}
	if f, err := s.OpenDerived(shas[0], "thumb"); err == nil {
		_ = f.Close()
		t.Error("the thumbnail of the unused file remains")
	}
	f, err := s.OpenDerived(shas[1], "thumb")
	if err != nil {
		t.Fatalf("a thumbnail still in use went: %v", err)
	}
	_ = f.Close()
	f, err = s.Open(shas[0])
	if err != nil {
		t.Fatalf("an original went: %v", err)
	}
	_ = f.Close()
}

func TestPutDoesNotMakeAFolderThatMustExist(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	s.FolderMustExist = true
	if _, _, err := s.Put(context.Background(), strings.NewReader("a"), 10); err == nil {
		t.Error("stored a file with the folder gone")
	}
	if _, err := os.Stat(filepath.Join(root, "files")); err == nil {
		t.Error("made the folder again")
	}
}

func TestPutCheckedStoresOnlyThePromisedFile(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	data := []byte("the promised file")
	n, sum := int64(len(data)), sumOf(data)
	for name, c := range map[string]struct {
		body string
		size int64
		sum  string
		want error
	}{
		"other bytes":     {"another file here", n, sum, ErrOtherFile},
		"shorter":         {"the promised", n, sum, ErrOtherFile},
		"other size":      {string(data), n + 1, sum, ErrOtherFile},
		"over the cap":    {strings.Repeat("x", 101), n, sum, ErrTooLarge},
		"size alone":      {string(data), n, "", ErrInvalid},
		"sum alone":       {string(data), 0, sum, ErrInvalid},
		"not a sum":       {string(data), n, "abc", ErrInvalid},
		"a negative size": {string(data), -1, sum, ErrInvalid},
	} {
		if _, _, err := s.PutChecked(bg, strings.NewReader(c.body), 100, c.size, c.sum, nil); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	if got := leftovers(t, s.root); len(got) != 0 {
		t.Fatalf("left %v", got)
	}

	dst, _ := s.Path(sum)
	told := ""
	sha, size, err := s.PutChecked(bg, bytes.NewReader(data), 100, n, sum, func(sha string) error {
		if _, err := os.Lstat(dst); err == nil {
			t.Error("told after the file took its place")
		}
		told = sha
		return nil
	})
	if err != nil || sha != sum || size != n || told != sum {
		t.Fatalf("%q %d %v, told %q", sha, size, err, told)
	}

	age(t, dst, time.Hour)
	before, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutChecked(bg, strings.NewReader("another file here"), 100, n, sum, nil); !errors.Is(err, ErrOtherFile) {
		t.Fatal(err)
	}
	after, err := os.Stat(dst)
	if err != nil || !after.ModTime().Equal(before.ModTime()) || len(leftovers(t, s.root)) != 1 {
		t.Fatalf("the stored file was touched: %v %v", err, leftovers(t, s.root))
	}
}

func TestPutCheckedStoresNothingWhenItCannotTellFirst(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	boom := errors.New("boom")
	if _, _, err := s.PutChecked(bg, strings.NewReader("x"), 100, 0, "", func(string) error { return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if got := leftovers(t, s.root); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func write(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMindTemporariesRemovesThoseUnderFilesAndNothingElse(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir())
	sha, _, err := s.Put(bg, strings.NewReader("an original"), 100)
	if err != nil {
		t.Fatal(err)
	}
	original, _ := s.Path(sha)
	write(t, filepath.Join(s.root, "files", tmpPrefix+"cut-off"))
	write(t, filepath.Join(filepath.Dir(original), tmpPrefix+"half-moved"))
	derived := write(t, filepath.Join(s.root, "derived", tmpPrefix+"d"))
	cached := write(t, filepath.Join(s.root, "cache", tmpPrefix+"c"))

	ctx, stop := context.WithCancel(bg)
	stop()
	s.MindTemporaries(ctx)

	want := []string{cached, derived, original}
	if got := leftovers(t, s.root); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}

// Not parallel: it reads the default logger.
func TestATemporaryFileGrownTooOldIsLoggedOnceWithoutItsName(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	s := New(t.TempDir())
	p := write(t, filepath.Join(s.root, "files", tmpPrefix+"secretname"))
	written := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, written, written); err != nil {
		t.Fatal(err)
	}
	// Uploads are not written in the folders of originals, so those are not read.
	deeper := write(t, filepath.Join(s.root, "files", "ab", tmpPrefix+"moved"))
	if err := os.Chtimes(deeper, written, written); err != nil {
		t.Fatal(err)
	}
	seen := s.logTooOld(written.Add(16*time.Minute), nil)
	if out.Len() != 0 {
		t.Fatalf("logged early: %s", out.String())
	}
	seen = s.logTooOld(written.Add(17*time.Minute), seen)
	s.logTooOld(written.Add(22*time.Minute), seen)
	if log := out.String(); strings.Count(log, "waiting copy too old") != 1 || strings.Contains(log, "secretname") {
		t.Errorf("log: %s", log)
	}
}
