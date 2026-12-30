package copies

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

var now = time.Unix(1_800_000_000, 0)

const (
	alex = 1 // may do anything in both collections
	sam  = 2 // may only view the first
	kim  = 3 // in no group
)

type archive struct {
	t *testing.T
	d *db.DB
}

// open makes three people and no papers.
func open(t *testing.T) archive {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	a := archive{t, d}
	a.exec(`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1), (2, 'sam@example.com', 1), (3, 'kim@example.com', 1)`)
	a.exec(`INSERT INTO collections (id, name) VALUES (1, 'Home'), (2, 'Work')`)
	a.exec(`INSERT INTO groups (id, name, perms) VALUES (101, 'Editors', ?), (102, 'Viewers', ?)`,
		int64(authz.View|authz.Edit|authz.Trash), int64(authz.View))
	a.exec(`INSERT INTO group_members (group_id, user_id) VALUES (101, 1), (102, 2)`)
	a.exec(`INSERT INTO group_collections (group_id, collection_id) VALUES (101, 1), (101, 2), (102, 1)`)
	return a
}

func (a archive) exec(q string, args ...any) {
	a.t.Helper()
	if _, err := a.d.W.Exec(q, args...); err != nil {
		a.t.Fatalf("%s: %v", q, err)
	}
}

// paper adds a paper that came in at its id, filed.
func (a archive) paper(id, collection, owner int) {
	a.t.Helper()
	a.exec(`INSERT INTO documents (id, collection_id, owner_id, sha256, source, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'upload', 'ready', ?, 1)`, id, collection, owner, strings.Repeat("0", 64), id)
}

// waits makes paper one that is being read and waits for the answer.
func (a archive) waits(ids ...int) {
	a.t.Helper()
	for _, id := range ids {
		a.exec(`UPDATE documents SET held = 1, status = 'needs_look', step = 'copy' WHERE id = ?`, id)
	}
}

func (a archive) pair(id, old, neu, asks int, state string) {
	a.t.Helper()
	a.exec(`INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, created_at) VALUES (?, ?, ?, ?, ?, ?)`, id, old, neu, asks, state, id)
}

func (a archive) job(doc int, kind, state, payload string) {
	a.t.Helper()
	a.exec(`INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (?, ?, ?, ?, 1, 1)`, doc, kind, state, payload)
}

func (a archive) get(q string, args ...any) string {
	a.t.Helper()
	var v sql.NullString
	if err := a.d.W.QueryRow(q, args...).Scan(&v); err != nil {
		a.t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

// shown is the paper's held flag, status and step, and jobs the ones it has.
func (a archive) shown(doc int) string {
	return a.get(`SELECT concat_ws('|', held, status, step) FROM documents WHERE id = ?`, doc)
}

func (a archive) jobs(doc int) string {
	return a.get(`SELECT group_concat(kind || ' ' || state || ' ' || payload, '; ' ORDER BY id) FROM jobs WHERE document_id = ?`, doc)
}

func (a archive) states() string {
	return a.get(`SELECT group_concat(id || ' ' || state, ', ' ORDER BY id) FROM copy_pairs`)
}

func (a archive) write(fn func(tx *sql.Tx) error) {
	a.t.Helper()
	if err := a.d.Write(context.Background(), fn); err != nil {
		a.t.Fatal(err)
	}
}

func (a archive) release(doc int64) {
	a.write(func(tx *sql.Tx) error { return Release(context.Background(), tx, doc, now) })
}

func (a archive) sweep() {
	a.write(func(tx *sql.Tx) error { return Sweep(context.Background(), tx, now) })
}

func (a archive) eligible(x, y int64) bool {
	a.t.Helper()
	ok, err := Eligible(context.Background(), a.d.R, x, y)
	if err != nil {
		a.t.Fatal(err)
	}
	return ok
}

const (
	released = "0|processing|classifying"
	held     = "1|needs_look|copy"
)

func TestAPairIsOldAndNewByWhenTheyCameInWhicheverAsks(t *testing.T) {
	for _, c := range []struct{ asks, other int64 }{{2, 1}, {1, 2}} {
		a := open(t)
		a.paper(1, 1, alex)
		a.paper(2, 1, alex)
		a.write(func(tx *sql.Tx) error { return Found(context.Background(), tx, c.asks, c.other, now) })
		got := a.get(`SELECT concat_ws('|', old_id, new_id, asks_id, state) FROM copy_pairs`)
		if want := fmt.Sprintf("1|2|%d|finding", c.asks); got != want {
			t.Errorf("asking %d: %s, want %s", c.asks, got, want)
		}
		// The same two are not asked about twice, in any state.
		a.exec(`UPDATE copy_pairs SET state = 'gone'`)
		a.write(func(tx *sql.Tx) error { return Found(context.Background(), tx, c.other, c.asks, now) })
		if got := a.get(`SELECT COUNT(*) || ' ' || state FROM copy_pairs`); got != "1 gone" {
			t.Errorf("asking %d again: %s", c.asks, got)
		}
	}
}

func TestAPaperThatWasFiledIsToldFromOneThatNeverWas(t *testing.T) {
	a := open(t)
	for id, history := range []string{
		1: `'reread', NULL, 0, NULL`,
		2: `'title', NULL, 0, NULL`,
		3: `'confirmed', 1, 0, NULL`,
		4: `'confirmed', 1, 0, 5`,
		5: `'copy', NULL, 0, NULL`,
		6: `'title', 1, 0, NULL`,
		// By someone whose account is gone.
		12: `'restored', NULL, 0, NULL`,
	} {
		if history == "" {
			continue
		}
		a.paper(id, 1, alex)
		a.exec(`UPDATE documents SET status = 'processing' WHERE id = ?`, id)
		a.exec(`INSERT INTO history (document_id, at, field, user_id, via_claude, undone_at) VALUES (?, 1, `+history+`)`, id)
	}
	a.paper(7, 1, alex)
	for id, set := range map[int]string{
		8:  `step = 'date'`,
		9:  `step = 'retry', doubt = 1`,
		10: `step = 'retry'`,
		11: `step = 'date', held = 1`,
	} {
		a.paper(id, 1, alex)
		a.exec(`UPDATE documents SET status = 'needs_look' WHERE id = ?`, id)
		a.exec(`UPDATE documents SET `+set+` WHERE id = ?`, id)
	}
	for id, want := range map[int64]bool{1: false, 2: true, 3: true, 4: false, 5: false, 6: false, 7: true, 8: true, 9: true, 10: false, 11: false, 12: false} {
		got, err := Filed(context.Background(), a.d.R, id)
		if err != nil || got != want {
			t.Errorf("paper %d: %v (%v), want %v", id, got, err, want)
		}
	}
}

func TestAPairIsMadeOnlyWhereSomeoneMayBeAskedAndTheUploaderSeesTheOlder(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.paper(2, 1, alex)
	a.paper(3, 2, sam) // in Work, uploaded by someone who cannot see Work
	a.paper(4, 1, kim) // by someone who sees only their own
	a.paper(5, 2, alex)
	if !a.eligible(1, 2) {
		t.Error("two papers of an editor are not asked about")
	}
	if a.eligible(3, 4) {
		t.Error("kim is told of a paper they cannot see")
	}
	if !a.eligible(1, 3) {
		t.Error("sam sees the older one, and alex may answer")
	}
	if a.eligible(5, 6) {
		t.Error("a missing paper")
	}

	a.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, sam)
	if a.eligible(1, 3) {
		t.Error("an uploader who is disabled sees only their own papers")
	}
	a.exec(`UPDATE documents SET owner_id = ? WHERE id = 1`, sam)
	if !a.eligible(1, 3) {
		t.Error("their own older paper is still theirs")
	}

	a.exec(`UPDATE documents SET trashed_at = 1 WHERE id = 1`)
	if a.eligible(1, 2) {
		t.Error("a paper in the Trash is no copy")
	}
	a.exec(`UPDATE documents SET trashed_at = NULL WHERE id = 1`)
	a.exec(`UPDATE groups SET perms = ? WHERE id = 101`, int64(authz.View|authz.Edit))
	if a.eligible(1, 2) {
		t.Error("nobody may answer")
	}
}

func TestAPaperIsFiledOnceTheLastQuestionAboutItClosesAndNotBefore(t *testing.T) {
	a := open(t)
	for id := 1; id <= 3; id++ {
		a.paper(id, 1, alex)
	}
	a.waits(3)
	a.pair(1, 1, 3, 3, "open")
	a.pair(2, 2, 3, 3, "finding")
	a.release(3)
	a.exec(`UPDATE copy_pairs SET state = 'answered' WHERE id = 1`)
	a.release(3)
	if got := a.shown(3); got != held {
		t.Fatalf("released with a question open: %s", got)
	}
	a.exec(`UPDATE copy_pairs SET state = 'answered' WHERE id = 2`)
	a.exec(`UPDATE documents SET trashed_at = 1 WHERE id = 3`)
	a.release(3)
	if got := a.shown(3); got != held {
		t.Fatalf("released in the Trash: %s", got)
	}
	a.exec(`UPDATE documents SET trashed_at = NULL WHERE id = 3`)
	a.release(3)
	a.release(1) // was not waiting
	if got := a.shown(3); got != released {
		t.Errorf("after the last one: %s", got)
	}
	if got := a.shown(1) + " " + a.jobs(1); got != "0|ready| " {
		t.Errorf("a paper that never waited: %s", got)
	}
}

func TestAReleasedPaperGetsAFilingJobUnlessOneWillFileIt(t *testing.T) {
	const last = `{"given_up":[2],"waiting_since":5}`
	for name, c := range map[string]struct {
		kind, state string
		want        string
	}{
		"a queued one":   {"classify", "queued", "classify queued {}"},
		"a running one":  {"ocr", "running", "ocr running {}"},
		"only embedding": {"embed", "queued", "embed queued {}; classify queued {}"},
		"a done one":     {"classify", "done", "classify done {}; classify queued {}"},
	} {
		a := open(t)
		a.paper(1, 1, alex)
		a.waits(1)
		a.job(1, c.kind, c.state, `{}`)
		a.release(1)
		if got := a.jobs(1); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}

	a := open(t)
	a.paper(1, 1, alex)
	a.waits(1)
	a.job(1, "classify", "done", last)
	a.release(1)
	if got := a.get(`SELECT payload FROM jobs WHERE state = 'queued'`); got != `{"given_up":[2]}` {
		t.Errorf("the job carries %s", got)
	}
}

func TestHoldingAPaperDropsWhatWouldFileIt(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.exec(`UPDATE documents SET status = 'processing', step = 'classifying', reason = 'x', ai_blocked = 1`)
	a.job(1, "classify", "running", `{}`)
	a.job(1, "extract", "queued", `{}`)
	a.job(1, "embed", "queued", `{}`)
	a.write(func(tx *sql.Tx) error { return Hold(context.Background(), tx, 1, now) })
	if got := a.get(`SELECT concat_ws('|', held, status, step, reason, ai_blocked) FROM documents`); got != "1|needs_look|copy||0" {
		t.Errorf("the paper is %s", got)
	}
	if got := a.jobs(1); got != "classify running {}; embed queued {}" {
		t.Errorf("jobs %s", got)
	}
}

func TestAPaperReleasedAfterWaitingStillKnowsThePagesWereGivenUpOn(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.job(1, "classify", "queued", `{"gave_up":true}`)
	a.write(func(tx *sql.Tx) error { return Hold(context.Background(), tx, 1, now) })
	a.release(1)
	if got := a.jobs(1); got != `classify done {"gave_up":true}; classify queued {"gave_up":true}` {
		t.Errorf("jobs %s", got)
	}
}

func TestAPaperPutInTheTrashTakesItsQuestionsAway(t *testing.T) {
	a := open(t)
	for id := 1; id <= 3; id++ {
		a.paper(id, 1, alex)
	}
	a.waits(2, 3)
	a.pair(1, 1, 2, 2, "open")
	a.pair(2, 1, 3, 3, "finding")
	a.pair(3, 2, 3, 3, "open")
	a.exec(`UPDATE documents SET trashed_at = 1 WHERE id = 1`)
	a.write(func(tx *sql.Tx) error { return Left(context.Background(), tx, 1, now) })
	if got := a.states(); got != "1 gone, 2 gone, 3 open" {
		t.Errorf("pairs %s", got)
	}
	if got, other := a.shown(2), a.shown(3); got != released || other != held {
		t.Errorf("paper 2 %s, paper 3 %s", got, other)
	}
}

func TestADroppedScanTakenBackByHandKeepsBothAndOtherQuestionsReturn(t *testing.T) {
	a := open(t)
	for id := 1; id <= 4; id++ {
		a.paper(id, 1, alex)
	}
	a.waits(1)
	a.pair(1, 1, 2, 2, "answered")
	a.exec(`UPDATE copy_pairs SET answer = 'new', undo = '{}'`)
	a.pair(2, 1, 3, 3, "gone")
	a.exec(`UPDATE copy_pairs SET look = '{}' WHERE id = 2`)
	a.pair(3, 1, 4, 4, "gone")
	a.pair(4, 2, 4, 4, "gone") // of other papers
	a.write(func(tx *sql.Tx) error { return Back(context.Background(), tx, 1, now) })
	if got := a.states(); got != "1 answered, 2 open, 3 finding, 4 gone" {
		t.Errorf("pairs %s", got)
	}
	if got := a.get(`SELECT concat_ws('|', answer, coalesce(undo, 'none')) FROM copy_pairs WHERE id = 1`); got != "both|none" {
		t.Errorf("the answer is %s", got)
	}
	if got := a.shown(1); got != released {
		t.Errorf("the scan taken back is %s", got)
	}

	// An answer that dropped the other scan stands.
	a.exec(`UPDATE copy_pairs SET answer = 'old', undo = '{}' WHERE id = 1`)
	a.write(func(tx *sql.Tx) error { return Back(context.Background(), tx, 1, now) })
	if got := a.get(`SELECT answer FROM copy_pairs WHERE id = 1`); got != "old" {
		t.Errorf("the answer became %s", got)
	}
}

func TestTwoPapersToldApartAreNotAskedAboutWhenOneLeavesTheTrash(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.paper(2, 1, alex)
	a.pair(1, 1, 2, 2, "gone")
	a.exec(`UPDATE copy_pairs SET look = '{"judged":true,"other":true,"apart":true}'`)
	a.write(func(tx *sql.Tx) error {
		ctx := context.Background()
		return errors.Join(Left(ctx, tx, 1, now), Back(ctx, tx, 1, now))
	})
	if got := a.states(); got != "1 gone" {
		t.Errorf("pairs %s", got)
	}
}

func TestSweepFreesAPaperWhoseQuestionMayNoLongerBeAsked(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.paper(2, 1, sam)
	a.waits(2)
	a.pair(1, 1, 2, 2, "open")
	a.sweep()
	if got := a.states() + " " + a.shown(2); got != "1 open "+held {
		t.Fatalf("an askable question: %s", got)
	}
	// The uploader of the newer scan loses sight of the older one.
	a.exec(`UPDATE documents SET collection_id = 2 WHERE id = 1`)
	a.sweep()
	if got := a.states() + " " + a.shown(2); got != "1 gone "+released {
		t.Errorf("after it: %s", got)
	}
}

func TestSweepFreesAPaperWhoseOtherScanIsDeletedForGood(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.paper(2, 1, alex)
	a.waits(2)
	a.pair(1, 1, 2, 2, "open")
	a.exec(`DELETE FROM documents WHERE id = 1`)
	a.sweep()
	if got := a.shown(2); got != released {
		t.Errorf("the paper left is %s", got)
	}
}

func TestSweepGivesAWaitingPaperBackTheStatusAFailedJobWroteOver(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.paper(2, 1, alex)
	a.waits(2)
	a.pair(1, 1, 2, 2, "open")
	a.exec(`UPDATE documents SET step = 'filing', reason = 'Something failed', ai_blocked = 1 WHERE id = 2`)
	a.job(2, "classify", "queued", `{}`)
	a.sweep()
	if got := a.shown(2); got != "1|needs_look|filing" {
		t.Fatalf("while a job is still due: %s", got)
	}
	a.exec(`UPDATE jobs SET state = 'failed'`)
	a.sweep()
	if got := a.get(`SELECT concat_ws('|', held, status, step, reason, ai_blocked) FROM documents WHERE id = 2`); got != "1|needs_look|copy||0" {
		t.Errorf("after it: %s", got)
	}
}

func TestSweepQueuesFilingForAReleasedPaperThatLostItsJob(t *testing.T) {
	a := open(t)
	a.paper(1, 1, alex)
	a.paper(2, 1, alex)
	a.paper(3, 1, alex) // in no pair
	a.pair(1, 1, 2, 2, "answered")
	a.exec(`UPDATE documents SET status = 'processing' WHERE id IN (2, 3)`)
	// Released while its job was still marked running, which then ended.
	a.job(2, "classify", "done", `{}`)
	a.sweep()
	if got := a.jobs(2); got != "classify done {}; classify queued {}" {
		t.Errorf("jobs %s", got)
	}
	if got := a.jobs(3) + a.jobs(1); got != "" {
		t.Errorf("others got %s", got)
	}
}

func TestTheOldestOpenQuestionIsAskedOfWhoMayAnswer(t *testing.T) {
	a := open(t)
	for id := 1; id <= 4; id++ {
		a.paper(id, 1, alex)
	}
	a.pair(1, 1, 4, 4, "finding")
	a.pair(2, 2, 4, 4, "open")
	a.pair(3, 3, 4, 4, "open")
	a.exec(`UPDATE copy_pairs SET look = '{"suggest":"old","judged":true,"new":{"pages":1},"old":{"pages":2}}' WHERE id = 2`)
	editor := authz.Principal{UserID: alex, Collections: []int64{1}, Perms: authz.View | authz.Edit | authz.Trash}
	viewer := authz.Principal{UserID: sam, Collections: []int64{1}, Perms: authz.View}
	ctx := context.Background()

	pair, err := Asked(ctx, a.d.R, editor, 4)
	if err != nil || pair == nil || pair.ID != 2 || pair.Old != 2 || pair.New != 4 || pair.Asks != 4 || pair.Look.Old.Pages != 2 {
		t.Fatalf("asked %+v, %v", pair, err)
	}
	if pair, err := Asked(ctx, a.d.R, viewer, 4); err != nil || pair != nil {
		t.Errorf("a viewer is asked %+v, %v", pair, err)
	}
	for who, want := range map[*authz.Principal]bool{&editor: true, &viewer: false} {
		if got, err := MayAnswer(ctx, a.d.R, *who, 2); err != nil || got != want {
			t.Errorf("may answer %v, %v, want %v", got, err, want)
		}
	}
	a.exec(`UPDATE documents SET trashed_at = 1 WHERE id = 2`)
	if pair, err := Asked(ctx, a.d.R, editor, 4); err != nil || pair == nil || pair.ID != 3 {
		t.Errorf("with a scan in the Trash, asked %+v, %v", pair, err)
	}
}
