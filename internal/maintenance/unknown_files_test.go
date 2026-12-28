package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setAside(t *testing.T, e env, name string) string {
	t.Helper()
	p := filepath.Join(e.dir, "orphans", name[:2], name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	long := noon.Add(-OrphanRetention - time.Hour)
	if err := os.Chtimes(p, long, long); err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, e env) Result {
	t.Helper()
	res, err := e.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestASetAsideFileThatADocumentNeedsGoesBack(t *testing.T) {
	e := newEnv(t)
	addDoc(t, e, 1, sha('a'), nil, 0)
	aside := setAside(t, e, sha('a'))
	run(t, e)
	back, _ := e.Files.Path(sha('a'))
	if !exists(back) || exists(aside) {
		t.Errorf("in files: %v, still set aside: %v", exists(back), exists(aside))
	}
}

func TestOnlyTheFilesOfDeletedDocumentsAndHeldMessagesAreCleanedAway(t *testing.T) {
	e := newEnv(t)
	old := noon.Add(-48 * time.Hour)
	// Most of what is here was deleted, and one file the database never heard of.
	gone, goneSHA := putOld(t, e, "deleted document", old)
	held, heldSHA := putOld(t, e, "filed message", old)
	again, againSHA := putOld(t, e, "uploaded again", old)
	never, _ := putOld(t, e, "never recorded", old)
	addDoc(t, e, 1, goneSHA, nil, 0)
	addDoc(t, e, 2, againSHA, nil, 0)
	exec(t, e.DB, `INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('a@example.com', 0, ?, 1, ?)`,
		heldSHA, noon.Add(time.Hour).Unix())
	exec(t, e.DB, `DELETE FROM documents`)
	exec(t, e.DB, `DELETE FROM held_mail`)
	addDoc(t, e, 3, againSHA, nil, 0)

	res := run(t, e)
	for p, want := range map[string]bool{gone: false, held: false, again: true, never: true} {
		if exists(p) != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(p)[:8], exists(p), want)
		}
	}
	if res.Unknown != 1 {
		t.Errorf("unknown files = %d, want 1", res.Unknown)
	}
}

func TestASetAsideFileTheDatabaseNeverKnewIsNotDeleted(t *testing.T) {
	e := newEnv(t)
	aside := setAside(t, e, sha('a'))
	res := run(t, e)
	if !exists(aside) || res.Unknown != 1 {
		t.Errorf("still there: %v, unknown files = %d", exists(aside), res.Unknown)
	}
}

func TestAFileUploadedAgainAfterItsRecordedDeletionIsKept(t *testing.T) {
	e := newEnv(t)
	p, h := putOld(t, e, "bill", noon)
	// A restored snapshot still holds the deletion, but the file has been written since.
	deleted(t, e, h)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	e.Now = func() time.Time { return later.Add(72 * time.Hour) }
	if res := run(t, e); !exists(p) || res.Unknown != 1 {
		t.Errorf("kept: %v, unknown files = %d", exists(p), res.Unknown)
	}
}

func TestASecondCopyOfAFileUploadedAgainIsRemoved(t *testing.T) {
	e := newEnv(t)
	p, h := putOld(t, e, "x", noon)
	addDoc(t, e, 1, h, nil, 0)
	aside := setAside(t, e, h)
	run(t, e)
	if exists(aside) || !exists(p) {
		t.Errorf("second copy still there: %v, the file: %v", exists(aside), exists(p))
	}
}

func TestAFolderThatCannotBeReadDoesNotStopTheOthersGoingBack(t *testing.T) {
	e := newEnv(t)
	addDoc(t, e, 1, sha('b'), nil, 0)
	locked := filepath.Dir(setAside(t, e, sha('a')))
	setAside(t, e, sha('b'))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	res := run(t, e)
	if back, _ := e.Files.Path(sha('b')); !exists(back) {
		t.Error("the needed file did not go back")
	}
	if stepErr(res, "orphans") == "" {
		t.Error("the run does not say anything is wrong")
	}
}

func TestSnapshotsHeldForUnknownFilesAreBoundedAndKeepTheOnesFromBefore(t *testing.T) {
	e := newEnv(t)
	// Many documents, and one file among them that is not accounted for.
	for i := range 20 {
		addDoc(t, e, int64(i+1), sha("0123456789abcdefghij"[i]), nil, 0)
	}
	stray, _ := putOld(t, e, "stray", noon.Add(-48*time.Hour))
	backup := filepath.Join(e.dir, "backup")
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	before := []string{"archive-20200101.db", "archive-20200102.db", "archive-20200103.db"}
	for _, name := range before {
		if err := os.WriteFile(filepath.Join(backup, name), []byte("good"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snapshots := func() []string {
		t.Helper()
		m, err := filepath.Glob(filepath.Join(backup, "archive-*.db"))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for night := range 8 {
		e.Now = func() time.Time { return noon.Add(time.Duration(night) * 24 * time.Hour) }
		run(t, e)
	}
	if got := snapshots(); len(got) != 6 {
		t.Errorf("%d snapshots held, want the 3 from before and the newest 3: %v", len(got), got)
	}
	for _, name := range before {
		if !exists(filepath.Join(backup, name)) {
			t.Errorf("%s was removed", name)
		}
	}
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	run(t, e)
	if got := snapshots(); len(got) != 3 {
		t.Errorf("once all files are accounted for: %v", got)
	}
}

// The guide's remove command spares files newer than the list.
func TestTheListOfUnknownFilesIsDatedBeforeAnythingWrittenDuringItsRun(t *testing.T) {
	e := newEnv(t)
	putOld(t, e, "stray", noon.Add(-48*time.Hour))
	run(t, e)
	list, err := os.Stat(filepath.Join(e.dir, "unknown-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// A shell may compare whole seconds only, so the very second the run began must count as newer.
	if !list.ModTime().Before(noon.Truncate(time.Second)) {
		t.Errorf("the list is dated %v, not before the run that began at %v", list.ModTime(), noon)
	}
}
