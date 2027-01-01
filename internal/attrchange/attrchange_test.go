package attrchange_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
)

var (
	ctx   = context.Background()
	noon  = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	admin = authz.Principal{UserID: 1, Perms: authz.View | authz.Edit | authz.ManageSettings | authz.Trash, AllCollections: true}
	// limited manages Settings but sees only the first collection.
	limited = authz.Principal{UserID: 2, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}
)

type world struct {
	t     *testing.T
	d     *db.DB
	s     *attrchange.Service
	store *store.Store
	clock time.Time
}

// newWorld has three ready documents, the third trashed, with every ready-made
// attribute but Number and About off.
func newWorld(t *testing.T) *world {
	t.Helper()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	w := &world{t: t, d: d, store: store.New(d), clock: noon}
	w.s = &attrchange.Service{DB: d, Now: func() time.Time { return w.clock }}
	w.exec(`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1), (2, 'sam@example.com', 'Sam', 1)`)
	w.exec(`INSERT INTO collections (id, name) VALUES (1, 'Household'), (2, 'Robin')`)
	for id := 1; id <= 3; id++ {
		w.doc(int64(id))
	}
	w.exec(`UPDATE documents SET trashed_at = 5 WHERE id = 3`)
	return w
}

func (w *world) doc(id int64) {
	w.exec(`INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, size, pages, source, created_at, updated_at)
		VALUES (?, 1, 1, 'Bill ' || ?, 'ready', 'f.pdf', 'application/pdf', ?, 1, 1, 'upload', 1, ?)`, id, id, strings.Repeat("a", 64), id)
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.d.W.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

// rows is what a query returns, one line a row.
func (w *world) rows(q string) string {
	w.t.Helper()
	r, err := w.d.R.QueryContext(ctx, q)
	if err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	defer func() { _ = r.Close() }()
	cols, _ := r.Columns()
	var out []string
	for r.Next() {
		v := make([]sql.NullString, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if err := r.Scan(p...); err != nil {
			w.t.Fatal(err)
		}
		line := make([]string, len(cols))
		for i := range v {
			line[i] = v[i].String
		}
		out = append(out, strings.Join(line, "|"))
	}
	if err := r.Err(); err != nil {
		w.t.Fatal(err)
	}
	return strings.Join(out, "; ")
}

func (w *world) want(q, want string) {
	w.t.Helper()
	if got := w.rows(q); got != want {
		w.t.Errorf("%s\n got %q\nwant %q", q, got, want)
	}
}

// held is everything documents and lists hold, but for the times.
func (w *world) held() string {
	w.t.Helper()
	var out []string
	for _, q := range []string{
		`SELECT id, sender_id, type_id, note, set_by_person FROM documents ORDER BY id`,
		`SELECT * FROM senders ORDER BY id`, `SELECT * FROM types ORDER BY id`, `SELECT * FROM tags ORDER BY id`, `SELECT * FROM people ORDER BY id`,
		`SELECT * FROM document_tags ORDER BY 1, 2`, `SELECT * FROM document_people ORDER BY 1, 2`,
		`SELECT * FROM attribute_values ORDER BY id`, `SELECT * FROM attribute_ids ORDER BY 1, 2`,
		`SELECT attribute_id, name, value_id FROM attribute_aliases ORDER BY 1, 2`,
		`SELECT document_id, attribute_id, value_id, printed FROM document_values ORDER BY 1, 2, 3`,
		`SELECT * FROM document_details ORDER BY 1, 2`, `SELECT * FROM document_by_hand ORDER BY 1, 2`,
	} {
		out = append(out, w.rows(q))
	}
	return strings.Join(out, "\n")
}

func (w *world) on(keys ...string) {
	w.t.Helper()
	for _, k := range keys {
		w.exec(`UPDATE attributes SET enabled = 1 WHERE key = ?`, k)
	}
}

func (w *world) add(name string, kind attributes.Kind) string {
	w.t.Helper()
	a, err := w.s.Add(ctx, admin, attrchange.New{Name: name, Kind: kind, Rule: "The " + strings.ToLower(name) + "."})
	if err != nil {
		w.t.Fatal(err)
	}
	return a.Key
}

func (w *world) set(doc int64, key string, c api.AttributeChange) {
	w.t.Helper()
	w.edit(doc, api.PatchRequest{Attributes: map[string]api.AttributeChange{key: c}})
}

func (w *world) edit(doc int64, r api.PatchRequest) {
	w.t.Helper()
	if _, err := w.store.Edit(ctx, admin, doc, r); err != nil {
		w.t.Fatalf("edit %+v: %v", r, err)
	}
}

func named(n ...string) []api.SetRef {
	out := []api.SetRef{}
	for _, v := range n {
		out = append(out, api.SetRef{Name: v})
	}
	return out
}

func one(n string) api.AttributeChange  { return api.AttributeChange{Ref: &api.SetRef{Name: n}} }
func text(s string) api.AttributeChange { return api.AttributeChange{Text: &s} }
func id(s string) api.AttributeChange   { return api.AttributeChange{ID: &s} }
func ptr[T any](v T) *T                 { return &v }
func on(v bool) attrchange.Patch        { return attrchange.Patch{On: &v} }

func (w *world) patch(key string, p attrchange.Patch) attrchange.Attribute {
	w.t.Helper()
	a, err := w.s.Edit(ctx, admin, key, p)
	if err != nil {
		w.t.Fatalf("patch %s: %v", key, err)
	}
	return a
}

func (w *world) delete(key string) {
	w.t.Helper()
	if err := w.s.Delete(ctx, admin, key, true); err != nil {
		w.t.Fatalf("delete %s: %v", key, err)
	}
}

func (w *world) merge(from, into string) string {
	w.t.Helper()
	batch, err := w.s.Merge(ctx, admin, from, into)
	if err != nil {
		w.t.Fatalf("merge %s into %s: %v", from, into, err)
	}
	return batch
}

// last is the newest change's batch.
func (w *world) last() string {
	return w.rows(`SELECT batch FROM attribute_changes ORDER BY id DESC LIMIT 1`)
}

func (w *world) undo(batch string) {
	w.t.Helper()
	if _, err := w.s.Undo(ctx, admin, batch, false); err != nil {
		w.t.Fatalf("undo: %v", err)
	}
}

// refused is what a change was refused with.
func refused(t *testing.T, err error) string {
	t.Helper()
	var r *attrchange.Refusal
	if !errors.As(err, &r) || !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("got %v, want a refusal", err)
	}
	return r.Text()
}

func TestADeleteShowsWhatIsLostBeforeAnythingIs(t *testing.T) {
	w := newWorld(t)
	team := w.add("Team", attributes.One)
	w.set(1, team, one("Under-12s"))
	w.set(2, team, one("Under-9s"))
	// The third document is in Trash already, where it takes no edit.
	w.exec(`INSERT INTO document_values SELECT 3, attribute_id, id, 1, '' FROM attribute_values WHERE name = 'Under-9s' AND attribute_id = (SELECT id FROM attributes WHERE key = ?)`, team)

	err := w.s.Delete(ctx, admin, team, false)
	var impact *attrchange.ImpactError
	if !errors.As(err, &impact) {
		t.Fatalf("got %v", err)
	}
	im := impact.Impact
	if im.Documents != 2 || im.InTrash != 1 || im.Values != 2 || !slices.Equal(im.Samples, []string{"Bill 2", "Bill 1"}) {
		t.Errorf("impact %+v", im)
	}
	w.want(`SELECT COUNT(*) FROM attributes WHERE deleted_at IS NOT NULL`, "0")
	w.want(`SELECT COUNT(*) FROM attribute_changes WHERE action = 'delete'`, "0")

	// The undo of the add is a delete too.
	add := w.rows(`SELECT batch FROM attribute_changes WHERE action = 'add'`)
	_, err = w.s.Undo(ctx, admin, add, false)
	if !errors.As(err, &impact) {
		t.Fatalf("undo of the add: %v", err)
	}
	w.want(`SELECT COUNT(*) FROM attributes WHERE deleted_at IS NOT NULL`, "0")
	w.want(`SELECT COUNT(*) FROM attribute_changes`, "1")

	// Confirmed, it is recorded as a delete and comes back by its own undo.
	before := w.held()
	if _, err := w.s.Undo(ctx, admin, add, true); err != nil {
		t.Fatal(err)
	}
	w.want(`SELECT action FROM attribute_changes ORDER BY id DESC LIMIT 1`, "delete")
	w.undo(w.last())
	w.want(`SELECT COUNT(*) FROM attributes WHERE deleted_at IS NOT NULL`, "0")
	if got := w.held(); got != before {
		t.Errorf("came back as\n%s\nwant\n%s", got, before)
	}
}

func TestADeleteAndItsUndoKeepEveryValueMarkAliasAndID(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	w.edit(1, api.PatchRequest{Sender: &api.SetRef{Name: "Acme Energy"}})
	w.set(1, "account", id("1234 5678"))
	w.exec(`INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT a.id, 'Acme', s.id FROM attributes a, senders s WHERE a.key = 'sender'`)
	before := w.held()
	history := w.rows(`SELECT document_id, field, old, new FROM history ORDER BY id`)

	for _, key := range []string{"sender", "account"} {
		w.delete(key)
		if got := w.held(); got != before {
			t.Errorf("%s: the delete touched values:\n%s", key, got)
		}
		w.undo(w.last())
		if got := w.held(); got != before {
			t.Errorf("%s: after the undo\n%s\nwant\n%s", key, got, before)
		}
	}
	w.want(`SELECT document_id, field, old, new FROM history ORDER BY id`, history)
}

func TestOnlyWhoSeesEveryCollectionDeletesOrMerges(t *testing.T) {
	w := newWorld(t)
	a, b := w.add("Club", attributes.One), w.add("Team", attributes.One)
	refused(t, w.s.Delete(ctx, limited, a, true))
	_, err := w.s.Merge(ctx, limited, a, b)
	refused(t, err)
	w.want(`SELECT COUNT(*) FROM attributes WHERE deleted_at IS NOT NULL`, "0")
}

func TestNamesRulesAndTheTwelveAreRefused(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	try := func(n attrchange.New) string {
		_, err := w.s.Add(ctx, admin, n)
		return refused(t, err)
	}
	for _, n := range []attrchange.New{
		{Name: " ", Kind: attributes.One, Rule: "r"},
		{Name: "CLUB", Kind: attributes.One, Rule: "r"},
		{Name: "date", Kind: attributes.One, Rule: "r"},
		{Name: strings.Repeat("é", 41), Kind: attributes.One, Rule: "r"},
		{Name: "Team", Kind: attributes.One, Rule: "  "},
		{Name: "Team", Kind: attributes.One, Rule: strings.Repeat("é", 1001)},
		{Name: "Team", Kind: "colour", Rule: "r"},
	} {
		try(n)
	}
	_, err := w.s.Edit(ctx, admin, club, attrchange.Patch{Everywhere: ptr(false), Collections: &[]int64{}})
	refused(t, err)
	_, err = w.s.Edit(ctx, admin, club, attrchange.Patch{Name: ptr("Note")})
	refused(t, err)
	w.want(`SELECT COUNT(*) FROM attribute_changes`, "1")

	// Five are on from the start and Club is the sixth.
	for i := range 6 {
		w.add(fmt.Sprint("Own ", i), attributes.Text)
	}
	if said := try(attrchange.New{Name: "Team", Kind: attributes.One, Rule: "r"}); !strings.Contains(said, "Twelve") {
		t.Errorf("a thirteenth: %q", said)
	}
	_, err = w.s.Edit(ctx, admin, "account", on(true))
	refused(t, err)
	// One brought back while twelve are on comes back off, by either kind of undo.
	w.delete(club)
	deleted := w.last()
	w.on("account")
	w.undo(deleted)
	w.want(`SELECT enabled, deleted_at FROM attributes WHERE key = '`+club+`'`, "0|")
	w.patch("account", on(false))
	off := w.last()
	w.patch(club, on(true))
	w.patch(club, on(false))
	w.on("account", club)
	w.on("due")
	w.exec(`UPDATE attributes SET enabled = 0 WHERE key = ?`, club)
	w.exec(`UPDATE attributes SET enabled = 0 WHERE key = 'account'`)
	w.on("expires")
	w.undo(off)
	w.want(`SELECT enabled FROM attributes WHERE key = 'account'`, "0")
}

func TestAnUndoIsRefusedWhileALaterChangeStandsOrTheNameIsTaken(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	added := w.last()
	w.patch(club, attrchange.Patch{Name: ptr("Side")})
	renamed := w.last()
	_, err := w.s.Undo(ctx, admin, added, false)
	if said := refused(t, err); said != "Undo the later change to “Side” first." {
		t.Errorf("said %q", said)
	}
	w.add("Club", attributes.One)
	_, err = w.s.Undo(ctx, admin, renamed, false)
	refused(t, err)
	w.want(`SELECT name FROM attributes WHERE key = '`+club+`'`, "Side")

	// Somebody who does not see everything cannot reach another's change.
	if _, err := w.s.Undo(ctx, limited, renamed, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("limited undo: %v", err)
	}
}

func TestAnEditIsUndoneAndShowOnRowsGoesBackToWhoHadIt(t *testing.T) {
	w := newWorld(t)
	due := w.patch("due", attrchange.Patch{OnRows: ptr(true)})
	if !due.OnRows {
		t.Fatal("not on rows")
	}
	w.want(`SELECT key FROM attributes WHERE on_rows = 1`, "due")
	w.undo(w.last())
	w.want(`SELECT key FROM attributes WHERE on_rows = 1`, "amount")
	_, err := w.s.Edit(ctx, admin, "tag", attrchange.Patch{OnRows: ptr(true)})
	refused(t, err)

	w.patch("about", attrchange.Patch{Name: ptr("Thing"), Unsure: ptr(attributes.AskMe), Everywhere: ptr(false), Collections: &[]int64{2}})
	w.undo(w.last())
	w.want(`SELECT name, unsure, everywhere, (SELECT COUNT(*) FROM attribute_collections) FROM attributes WHERE key = 'about'`, "About|guess|1|0")
}

// The update rewrites the record of an edit made while there were two answers.
func TestAnEditFromBeforeTheBestGuessIsUndone(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO attribute_changes (batch, at, user_id, via_claude, action, attribute_id, name, old, new)
		SELECT 'before', unixepoch('2026-06-15'), 1, 0, 'edit', id, name, '{"unsure":"leave"}', '{"unsure":"guess"}' FROM attributes WHERE key = 'about'`)
	w.undo("before")
	w.want(`SELECT unsure FROM attributes WHERE key = 'about'`, "leave")
}

func TestAnAnswerThatIsNoneOfTheThreeIsRefused(t *testing.T) {
	w := newWorld(t)
	_, err := w.s.Edit(ctx, admin, "about", attrchange.Patch{Unsure: ptr(attributes.Unsure("never"))})
	refused(t, err)
	w.want(`SELECT unsure FROM attributes WHERE key = 'about'`, "guess")
}

func TestADeletedAttributeGivesUpItsPlaceOnRowsAndTakesItBackOnlyWhileFree(t *testing.T) {
	w := newWorld(t)
	w.delete("amount")
	deleted := w.last()
	w.want(`SELECT COUNT(*) FROM attributes WHERE on_rows = 1`, "0")
	w.undo(deleted)
	w.want(`SELECT key FROM attributes WHERE on_rows = 1`, "amount")
	w.delete("amount")
	deleted = w.last()
	w.patch("due", attrchange.Patch{OnRows: ptr(true)})
	w.undo(deleted)
	w.want(`SELECT key FROM attributes WHERE on_rows = 1`, "due")
}

func TestDeletingSenderSaysThatAccountsLoseTheirNames(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	w.set(1, "account", id("1234 5678"))
	names := func() bool {
		im, err := w.s.Impact(ctx, admin, "sender")
		if err != nil {
			t.Fatal(err)
		}
		return im.NamesAccounts
	}
	if names() {
		t.Error("no account has a sender yet")
	}
	w.edit(1, api.PatchRequest{Sender: &api.SetRef{Name: "Acme Energy"}})
	if !names() {
		t.Error("an account is named after its sender")
	}
}

func TestMergingSenderSaysThatAccountsLoseTheirNames(t *testing.T) {
	w := newWorld(t)
	policy := w.add("Policy", attributes.ID)
	w.edit(1, api.PatchRequest{Sender: &api.SetRef{Name: "Acme Energy"}})
	names := func() bool {
		im, err := w.s.MergeImpact(ctx, admin, "sender", "type")
		if err != nil {
			t.Fatal(err)
		}
		return im.NamesAccounts
	}
	if names() {
		t.Error("no account is in use")
	}
	w.set(1, policy, id("AE-20417"))
	if !names() {
		t.Error("an account of the household's own attribute is named after its sender")
	}
}

func TestOffHidesFromSearchAndOnBringsItBack(t *testing.T) {
	w := newWorld(t)
	w.edit(1, api.PatchRequest{Type: &api.SetRef{Name: "Warranty"}})
	found := `SELECT COUNT(*) FROM fts_extra WHERE fts_extra MATCH 'warranty'`
	w.want(found, "1")
	before := w.held()
	w.patch("type", on(false))
	w.want(found, "0")
	w.patch("type", on(true))
	w.want(found, "1")
	if got := w.held(); got != before {
		t.Errorf("values changed:\n%s", got)
	}
}

func (w *world) review(doc int64) api.ReviewResponse {
	w.t.Helper()
	r, err := w.store.Review(ctx, admin, doc)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// waits leaves a document as filing does when it waits for a person.
func (w *world) waits(doc int64, step, reason, doubts string, doubt int) {
	w.exec(`UPDATE documents SET status = 'needs_look', step = ?, reason = ?, doubts = ? WHERE id = ?`, step, reason, doubts, doc)
	w.exec(`UPDATE documents SET doubt = ? WHERE id = ?`, doubt, doc)
}

const state = `SELECT status, step, reason, doubt FROM documents WHERE id = 1`

func TestQuestionsGoWithTheirAttributeAndComeBack(t *testing.T) {
	cases := map[string]struct {
		step, reason, doubts string
		doubt                int
		off                  string
		while                string
	}{
		"only about it": {"retry", "Two types fit.", `[{"field":"type","why":"Two types fit."}]`, 1, "type", "ready|||0"},
		"one of two": {"retry", "Two types fit.", `[{"field":"type","why":"Two types fit."},{"field":"sender","why":"Two names."}]`, 1,
			"type", "needs_look|retry|Two names.|1"},
		"waiting on the sender": {"sender", "No sender is named.", ``, 0, "sender", "ready|||0"},
		"waiting on the sender and a type": {"sender", "No sender is named.", `[{"field":"type","why":"Two types fit."}]`, 0,
			"sender", "needs_look|retry|Two types fit.|1"},
		"waiting on the date": {"date", "Two types fit.", `[{"field":"type","why":"Two types fit."}]`, 0, "type", "needs_look|date|The date is missing|0"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.waits(1, c.step, c.reason, c.doubts, c.doubt)
			was, asked := w.rows(state), w.review(1)
			w.patch(c.off, on(false))
			w.want(state, c.while)
			w.patch(c.off, on(true))
			w.want(state, was)
			if got := w.review(1); got.Cause != asked.Cause || !slices.EqualFunc(got.Doubts, asked.Doubts, func(a, b api.Doubt) bool {
				return a.Field == b.Field && a.Why == b.Why
			}) {
				t.Errorf("asks %+v, asked %+v", got, asked)
			}
			w.want(`SELECT COUNT(*) FROM held_questions`, "0")
		})
	}
}

// The reason of a document is shown in lists, to readers who may not know of
// the account a near ID is one character off.
func TestARewrittenReasonDoesNotTellOfANearAccount(t *testing.T) {
	const misread = "The ID may have been misread."
	w := newWorld(t)
	w.on("account", "expires")
	w.waits(1, "retry", "Two dates are printed.", `[{"field":"expires","why":"Two dates are printed."},
		{"field":"account","why":"It is one character off one you have."}]`, 1)
	const reason = `SELECT reason FROM documents WHERE id = 1`
	w.patch("expires", on(false))
	w.want(reason, misread)
	w.patch("account", on(false))
	w.patch("account", on(true))
	w.want(reason, misread)
}

func TestAHeldQuestionDoesNotReturnOnceAnswered(t *testing.T) {
	w := newWorld(t)
	doubts := `[{"field":"type","why":"Two types fit."},{"field":"sender","why":"Two names."}]`
	w.waits(1, "retry", "Two types fit.", doubts, 1)
	w.waits(2, "retry", "Two types fit.", `[{"field":"type","why":"Two types fit."}]`, 1)
	w.patch("type", on(false))
	// The sender's question is answered, and the second document is read again.
	if _, err := w.store.Confirm(ctx, admin, 1); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO history (document_id, at, user_id, field) VALUES (2, ?, 1, 'reread')`, w.clock.Unix()+1)
	w.patch("type", on(true))
	got := w.review(1)
	if len(got.Doubts) != 1 || got.Doubts[0].Field != "type" || got.Reason != "Two types fit." {
		t.Errorf("after confirming, asked %+v", got)
	}
	w.want(`SELECT status FROM documents WHERE id = 2`, "ready")
	w.want(`SELECT COUNT(*) FROM held_questions`, "0")
}

func TestTurningAnAttributeOffDropsWhatWasQueuedForIt(t *testing.T) {
	w := newWorld(t)
	w.on("due")
	w.exec(`INSERT INTO attribute_fills (attribute_id, document_id) SELECT id, 1 FROM attributes WHERE key = 'due'`)
	w.patch("due", on(false))
	w.want(`SELECT COUNT(*) FROM attribute_fills`, "0")
}

func TestOriginHasNoRuleIsNotMergedAndIsNeverSentToTheAI(t *testing.T) {
	w := newWorld(t)
	var asked atomic.Int32
	w.provider(func(rw http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.Error(rw, "no", http.StatusInternalServerError)
	})
	claude := admin
	claude.ViaClaude = true
	edited := func(p attrchange.Patch) (attrchange.Attribute, error) { return w.s.Edit(ctx, claude, "origin", p) }

	_, err := edited(attrchange.Patch{Rule: ptr("Say which.")})
	refused(t, err)
	got, err := edited(attrchange.Patch{On: ptr(true), Name: ptr("Born")})
	if err != nil || got.Name != "Born" || !got.Enabled {
		t.Fatalf("turned on and renamed: %+v, %v", got, err)
	}
	if len(got.Values) != 2 || got.Values[0].Name != "Digital-born" || got.Values[1].Name != "Scanned" {
		t.Errorf("values %+v", got.Values)
	}
	about := w.add("Club", attributes.One)
	_, err = w.s.Merge(ctx, admin, "origin", about)
	refused(t, err)
	_, err = w.s.Merge(ctx, admin, about, "origin")
	refused(t, err)
	if n := asked.Load(); n != 0 {
		t.Errorf("the AI was asked %d times", n)
	}
}

func TestADeletedAttributeIsBroughtBackByItsKey(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	w.set(1, club, one("Rowing"))
	_, err := w.s.Restore(ctx, admin, club)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("one not deleted: %v", err)
	}
	w.delete(club)

	got, err := w.s.Restore(ctx, admin, club)

	if err != nil || got.Name != "Club" || got.Documents != 1 {
		t.Fatalf("brought back %+v, %v", got, err)
	}
	// A ready-made one too old to undo comes back as it came.
	w.on("amount")
	w.delete("amount")
	w.clock = noon.Add(31 * 24 * time.Hour)
	if got, err = w.s.Restore(ctx, admin, "amount"); err != nil || got.DeletedAt != 0 {
		t.Errorf("put back %+v, %v", got, err)
	}
	// One of the household's own is past bringing back by then.
	w.delete(club)
	w.clock = w.clock.Add(31 * 24 * time.Hour)
	_, err = w.s.Restore(ctx, admin, club)
	refused(t, err)
}

func TestSetupChoosesWhatIsOnOnlyWhileNothingIsFiled(t *testing.T) {
	w := newWorld(t)
	refused(t, w.s.Setup(ctx, admin, []string{"due"}))
	w.exec(`DELETE FROM documents`)
	if err := w.s.Setup(ctx, admin, []string{"sender", "due"}); err != nil {
		t.Fatal(err)
	}
	w.want(`SELECT key FROM attributes WHERE enabled = 1 ORDER BY position`, "sender; due")
	w.want(`SELECT COUNT(*) FROM attribute_changes`, "0")
}

func TestPutBackADefaultBringsItBackEmptyOnceTheUndoIsOver(t *testing.T) {
	w := newWorld(t)
	w.on("amount")
	w.set(1, "amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "5", Currency: "GBP"}})
	w.edit(1, api.PatchRequest{Sender: &api.SetRef{Name: "Acme Energy"}})
	w.delete("amount")
	amount := w.last()
	w.delete("sender")
	sender := w.last()
	w.clock = noon.Add(29 * 24 * time.Hour)
	if _, err := w.s.PutBack(ctx, admin, "amount"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("put back within 30 days: %v", err)
	}
	w.clock = noon.Add(31 * 24 * time.Hour)
	for _, batch := range []string{amount, sender} {
		_, err := w.s.Undo(ctx, admin, batch, false)
		refused(t, err)
	}
	w.add("Sender", attributes.One)
	_, err := w.s.PutBack(ctx, admin, "sender")
	if said := refused(t, err); said != "You already have an attribute called “Sender”. Rename it first." {
		t.Errorf("said %q", said)
	}
	a, err := w.s.PutBack(ctx, admin, "amount")
	if err != nil {
		t.Fatal(err)
	}
	if !a.On() || !a.OnRows || a.Documents != 0 || a.MadeAt != w.clock.Unix() {
		t.Errorf("put back %+v", a)
	}
	w.want(`SELECT COUNT(*) FROM document_details`, "0")
}

func TestThePruneClearsOnlyWhatCanNoLongerBeUndone(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	w.edit(1, api.PatchRequest{Sender: &api.SetRef{Name: "Acme Energy"}, Type: &api.SetRef{Name: "Bill"}})
	w.set(1, "account", id("1234 5678"))
	club := w.add("Club", attributes.Several)
	w.set(1, club, api.AttributeChange{Refs: named("Chess")})
	w.delete("sender")
	w.delete("account")
	w.clock = noon.Add(24 * time.Hour)
	w.delete(club)

	w.clock = noon.Add(30*24*time.Hour + time.Hour)
	if n, err := w.s.Prune(ctx); err != nil || n != 2 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	w.want(`SELECT (SELECT COUNT(*) FROM senders), (SELECT sender_id FROM documents WHERE id = 1), (SELECT COUNT(*) FROM types),
		(SELECT COUNT(*) FROM attribute_ids), (SELECT COUNT(*) FROM attribute_values WHERE attribute_id <> (SELECT id FROM attributes WHERE key = 'origin')), (SELECT COUNT(*) FROM document_values)`, "0||1|0|1|1")
	w.want(`SELECT set_by_person & 4 FROM documents WHERE id = 1`, "0")
	// A year on, the list of changes no longer grows.
	w.clock = noon.Add(400 * 24 * time.Hour)
	if _, err := w.s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	w.want(`SELECT COUNT(*) FROM attribute_changes`, "0")
}

func TestChangesAreListedBySource(t *testing.T) {
	w := newWorld(t)
	claude := admin
	claude.ViaClaude = true
	if _, err := w.s.Add(ctx, claude, attrchange.New{Name: "Team", Kind: attributes.One, Rule: "r"}); err != nil {
		t.Fatal(err)
	}
	w.patch("due", on(true))
	theirs, err := w.s.Changes(ctx, admin, true, 0)
	if err != nil || len(theirs) != 1 || theirs[0].Action != "add" || theirs[0].Name != "Team" || theirs[0].Who != "Alex" || !theirs[0].CanUndo {
		t.Errorf("Claude's: %+v %v", theirs, err)
	}
	ours, err := w.s.Changes(ctx, admin, false, 0)
	if err != nil || len(ours) != 1 || ours[0].Key != "due" || ours[0].New.On == nil || !*ours[0].New.On {
		t.Errorf("people's: %+v %v", ours, err)
	}
	if got, _ := w.s.Changes(ctx, limited, false, 0); len(got) != 0 {
		t.Errorf("another's changes shown: %+v", got)
	}
	if n, err := w.s.CountByClaude(ctx, 1, noon.Add(-time.Hour)); err != nil || n != 1 {
		t.Errorf("counted %d %v", n, err)
	}
}

func TestLimitedSightIsToldWhyAnothersDeletedAttributeStaysDeleted(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	w.delete(club)

	_, err := w.s.Restore(ctx, limited, club)

	if got := refused(t, err); !strings.Contains(got, "sees every collection") {
		t.Errorf("told %q", got)
	}
}

// Filed documents hold an older rule's answers only after the rule was edited, so only then are they checked again.
func TestARuleCountsAsEditedOnlySinceTheAttributeWasAddedOrTurnedOn(t *testing.T) {
	w := newWorld(t)
	edited := func() bool {
		a, err := w.s.Get(ctx, admin, "due")
		if err != nil {
			t.Fatal(err)
		}
		return a.RuleEdited
	}
	is := func(want bool, after string) {
		t.Helper()
		if got := edited(); got != want {
			t.Errorf("edited %v after %s", got, after)
		}
	}
	is(false, "nothing")
	w.patch("due", attrchange.Patch{On: ptr(true)})
	w.patch("due", attrchange.Patch{Unsure: ptr(attributes.AskMe)})
	is(false, "a change of something else")
	w.patch("due", attrchange.Patch{Rule: ptr("The day it must be paid.")})
	is(true, "an edit of the rule")
	w.undo(w.last())
	is(false, "its undo")
	w.patch("due", attrchange.Patch{Rule: ptr("The day it must be paid.")})
	w.patch("due", attrchange.Patch{On: ptr(false)})
	w.patch("due", attrchange.Patch{On: ptr(true)})
	is(false, "turning it on again")
}
