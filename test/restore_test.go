package test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/maintenance"
)

// snapshotNow runs the nightly run and returns the path of the snapshot it wrote.
func (r *rig) snapshotNow(now time.Time) string {
	r.t.Helper()
	var res maintenance.Result
	poll(r.t, "the maintenance run is free", func() bool {
		var err error
		res, err = r.maintenanceAt(now).RunOnce(r.t.Context())
		if errors.Is(err, maintenance.ErrBusy) {
			return false
		}
		must(r.t, err)
		return true
	})
	if !res.OK {
		r.t.Fatalf("maintenance = %+v", res)
	}
	snaps, err := filepath.Glob(filepath.Join(r.data, "backup", "archive-*.db"))
	must(r.t, err)
	if len(snaps) != 1 {
		r.t.Fatalf("snapshots = %v", snaps)
	}
	return snaps[0]
}

func (r *rig) blob(sha string) string {
	p, err := r.app.Files.Path(sha)
	must(r.t, err)
	return p
}

func listing(t *testing.T, c *client) string {
	t.Helper()
	var lib api.DocumentsResponse
	c.get("/api/documents?sort=oldest").want(t, 200).into(t, &lib)
	var facets api.FacetsResponse
	c.get("/api/facets").want(t, 200).into(t, &facets)
	b, err := json.Marshal(map[string]any{"library": lib, "facets": facets})
	must(t, err)
	return string(b)
}

func TestRestoringTheNightlySnapshotBringsBackItsStateAndKeepsLaterFilesAsOrphans(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	billA := pdfOf("Electricity bill from Acme Energy for the quarter.")
	billB := pdfOf("Water bill from Globex Water for the quarter.")
	ids := web.upload(t, map[string][]byte{"a.pdf": billA, "b.pdf": billB})
	for _, id := range ids {
		web.settled(t, id)
	}
	idA, idB := r.idOf("a.pdf"), r.idOf("b.pdf")
	snapshot := r.snapshotNow(time.Now())
	atSnapshot := listing(t, web)

	// Life goes on after the snapshot: a new document, an edit and a document in the Trash.
	lateID := web.upload(t, map[string][]byte{"late.pdf": pdfOf("Gas bill from Initech Gas, arrived after the snapshot.")})[0]
	web.settled(t, lateID)
	lateSHA := r.sha(lateID)
	patch(t, web, idA, api.PatchRequest{Title: ptr("Renamed after the snapshot")})
	web.send("POST", "/api/documents/"+itoa(idB)+"/trash", nil).want(t, 204)
	if listing(t, web) == atSnapshot {
		t.Fatal("the later changes left no trace, so the restore proves nothing")
	}
	if _, err := os.Stat(r.blob(lateSHA)); err != nil {
		t.Fatal(err)
	}

	// The restore, exactly as docs/backup.md gives it.
	guide, err := os.ReadFile("../docs/backup.md")
	must(t, err)
	for _, step := range []string{"rm -f archive.db-wal archive.db-shm", "cp backup/archive-", "archive.db", "orphans/<ab>/<sha>", "upload it again"} {
		if !strings.Contains(string(guide), step) {
			t.Fatalf("docs/backup.md no longer says %q; update the test with the guide", step)
		}
	}
	r.stop()
	db := filepath.Join(r.data, "archive.db")
	for _, left := range []string{db + "-wal", db + "-shm"} { // what the replaced database leaves behind
		must(t, os.WriteFile(left, bytes.Repeat([]byte{0xA5}, 4096), 0o600))
	}
	must(t, os.Remove(db+"-wal"))
	must(t, os.Remove(db+"-shm"))
	data, err := os.ReadFile(snapshot)
	must(t, err)
	must(t, os.WriteFile(db, data, 0o600))
	r.boot()

	if got := listing(t, web); got != atSnapshot {
		t.Errorf("after the restore the library is not what the snapshot held:\n got %s\nwant %s", got, atSnapshot)
	}
	web.get("/api/documents/"+itoa(lateID)).want(t, 404)

	// The next clean-up (a day on: younger files are spared in case they are mid-ingest) moves the late file aside, and only that one.
	res, err := r.maintenanceAt(time.Now().Add(25 * time.Hour)).RunOnce(t.Context())
	must(t, err)
	if !res.OK {
		t.Fatalf("maintenance = %+v", res)
	}
	orphan := filepath.Join(r.data, "orphans", lateSHA[:2], lateSHA)
	if _, err := os.Stat(orphan); err != nil {
		t.Errorf("the file added after the snapshot is not in orphans/<ab>/<sha>: %v", err)
	}
	if _, err := os.Stat(r.blob(lateSHA)); !os.IsNotExist(err) {
		t.Errorf("the late file is still among the documents' files: %v", err)
	}
	for _, id := range []int64{idA, idB} {
		got := web.get("/api/documents/"+itoa(id)+"/download").want(t, 200)
		if len(got.Body) == 0 {
			t.Errorf("document %d lost its file", id)
		}
	}
	if got := web.get("/api/documents/" + itoa(idA) + "/download"); !bytes.Equal(got.Body, billA) {
		t.Error("document A's file changed")
	}
	if got := web.get("/api/documents/" + itoa(idB) + "/download"); !bytes.Equal(got.Body, billB) {
		t.Error("document B's file changed")
	}

	// The guide's way back for a document: take the file from orphans/ and upload it again.
	b, err := os.ReadFile(orphan)
	must(t, err)
	if !bytes.Contains(b, []byte("%PDF")) {
		t.Error("the file in orphans/ is not the document's file")
	}
	back := web.upload(t, map[string][]byte{"recovered.pdf": b})
	if len(back) != 1 || back[0] == 0 {
		t.Fatalf("uploading the orphaned file made no document: %v", back)
	}
	got := web.settled(t, back[0])
	if got.Status == "failed" || r.sha(back[0]) != lateSHA {
		t.Errorf("the uploaded orphan did not come back as the same file: status %q", got.Status)
	}
	web.get("/api/documents/"+itoa(back[0])).want(t, 200)
}

func (r *rig) idOf(filename string) int64 {
	var id int64
	must(r.t, r.app.DB.R.QueryRow(`SELECT id FROM documents WHERE filename = ?`, filename).Scan(&id))
	return id
}

func ptr[T any](v T) *T { return &v }
