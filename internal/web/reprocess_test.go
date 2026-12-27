package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

// routeFiler sizes and chooses every filed document and asks no AI. Every other
// method is left unimplemented.
type routeFiler struct {
	reprocess.Filer
	e *reprocessEnv
}

func (routeFiler) Ready(context.Context) (ai.Provider, string, bool, error) {
	return ai.Anthropic, "claude-haiku-5-5", true, nil
}

func (routeFiler) Scope(context.Context, []string) (reprocess.Scope, error) {
	return reprocess.Scope{Details: []string{"note"}, Text: true}, nil
}

func (f routeFiler) Size(ctx context.Context, p authz.Principal, _ reprocess.Subject, _ reprocess.Scope) (reprocess.Size, error) {
	var out reprocess.Size
	seen, args := authz.Visible(p, "d", authz.Live)
	err := f.e.DB.R.QueryRowContext(ctx, "SELECT count(*), count(*) FILTER (WHERE "+seen+") FROM documents d WHERE d.trashed_at IS NULL", args...). //nolint:gosec // the scope
																			Scan(&out.Documents, &out.Seen)
	out.Bytes = int64(out.Documents) * f.e.perDocument
	return out, err
}

func (routeFiler) Choose(ctx context.Context, tx *sql.Tx, run reprocess.Run) (int, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO reprocess_documents (run_id, document_id) SELECT ?, id FROM documents WHERE trashed_at IS NULL`, run.ID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

type reprocessEnv struct {
	*attrEnv
	perDocument int64 // bytes a document would send
}

func newReprocessEnv(t *testing.T) *reprocessEnv {
	t.Helper()
	e := &reprocessEnv{attrEnv: newAttrEnv(t), perDocument: 330_000}
	st := store.New(e.DB)
	svc := &reprocess.Service{DB: e.DB, Filer: routeFiler{e: e}, RunChanges: st.RunChanges, RunCounts: st.RunCounts,
		UndoRun: func(ctx context.Context, p authz.Principal, batch string) ([]api.SkippedDocument, error) {
			_, left, err := st.UndoRun(ctx, p, batch)
			var out []api.SkippedDocument
			for _, l := range left {
				out = append(out, api.SkippedDocument{ID: l.ID, Why: l.Why})
			}
			return out, err
		}}
	e.D.Reprocess = svc
	areas := e.D.Areas()
	areas.Settings = SettingsArea(SettingsDeps{DB: e.DB, Auth: e.Auth, Store: e.Settings, Taxonomy: e.D.Taxonomy,
		Attributes: e.D.Attributes, Health: health.New(), Log: seclog.New(e.DB), Reprocess: svc})
	areas.Session = SessionArea(SessionDeps{AuthDeps: AuthDeps{Auth: e.Auth, Settings: e.Settings}})
	e.H = newSweepServer(e.sweepFixture, Routes(areas))
	return e
}

// limit takes from Alex the sight of Sam's collection.
func (e *reprocessEnv) limit(t *testing.T) {
	t.Helper()
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
}

// press estimates and starts the instruction, adding it first.
func (e *reprocessEnv) press(t *testing.T, rule string) api.Run {
	t.Helper()
	rules := decodeInto[api.RulesResponse](t, e.call(e.Alex, "GET", "/api/rules", nil))
	e.ok(t, 200, "POST", "/api/rules/add", fmt.Sprintf(`{"text":%q,"version":%q}`, rule, rules.Version))
	subjects := fmt.Sprintf(`"subjects":[{"rules":[%q]}]`, rule)
	estimate := e.estimate(t, "{"+subjects+"}")
	body := e.ok(t, 200, "POST", "/api/reprocess", "{"+subjects+`,"agreed":"`+estimate.Agreed+`"}`)
	var out api.RunsResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Runs) != 1 {
		t.Fatalf("started %s: %v", body, err)
	}
	return out.Runs[0]
}

func (e *reprocessEnv) estimate(t *testing.T, body string) api.Estimate {
	t.Helper()
	var out api.Estimate
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", "/api/reprocess/estimate", body)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// wrote makes the run's change to each document, as a run writes it.
func (e *reprocessEnv) wrote(t *testing.T, run int64, docs ...int64) {
	t.Helper()
	for _, doc := range docs {
		e.exec(t, `INSERT INTO history (document_id, at, field, old, new, batch) SELECT ?, 2, 'note', '""', '"x"', batch FROM reprocess_runs WHERE id = ?`, doc, run)
		e.exec(t, `UPDATE documents SET note = 'x' WHERE id = ?`, doc)
		e.exec(t, `UPDATE reprocess_documents SET state = 'done' WHERE run_id = ? AND document_id = ?`, run, doc)
	}
}

func (e *reprocessEnv) activity(t *testing.T) []api.ChangeRow {
	t.Helper()
	got := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	if got.People == nil {
		return nil
	}
	var out []api.ChangeRow
	for _, r := range got.People.Rows {
		if r.Run != 0 {
			out = append(out, r)
		}
	}
	return out
}

func TestReprocessIsStartedOnlyAtTheAgreedEstimateAndOnce(t *testing.T) {
	e := newReprocessEnv(t)
	e.ok(t, 200, "POST", "/api/rules/add", `{"text":"Money: amounts in words","version":"`+
		decodeInto[api.RulesResponse](t, e.call(e.Alex, "GET", "/api/rules", nil)).Version+`"}`)
	const subjects = `"subjects":[{"rules":["Money: amounts in words"]}]`
	got := e.estimate(t, "{"+subjects+"}")
	if got.Documents != 2 || got.Rate != "half" || !got.Known || got.Cost == "" {
		t.Fatalf("estimate %+v", got)
	}
	for body, want := range map[string]string{
		"{" + subjects + `,"agreed":""}`:                                 `"error":"estimate_changed"`,
		`{"subjects":[{"rules":["Not stored"]}],"agreed":"x"}`:           `"estimate_changed"`,
		`{"subjects":[{"rules":["a"],"key":"note"}],"agreed":"x"}`:       `invalid request`,
		`{"subjects":[{"rules":["` + strings.Repeat("y", 1001) + `"]}]}`: `invalid request`,
		`{"subjects":[]}`: `invalid request`,
	} {
		rec := e.call(e.Alex, "POST", "/api/reprocess", strings.NewReader(body))
		if rec.Code < 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%.80s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM reprocess_runs`); n != 0 {
		t.Fatalf("%d runs before anything was agreed", n)
	}
	start := "{" + subjects + `,"agreed":"` + got.Agreed + `"}`
	e.ok(t, 200, "POST", "/api/reprocess", start)
	if body := e.ok(t, 409, "POST", "/api/reprocess", start); !strings.Contains(body, "already_running") {
		t.Errorf("twice: %s", body)
	}
	log := decodeInto[api.SecurityLogResponse](t, e.call(e.Alex, "GET", "/api/security-log?limit=1", nil)).Entries[0]
	if log.What != "Started reprocessing documents" || !strings.HasPrefix(log.Subject, "instructions, about $") || strings.Contains(log.Subject, "words") {
		t.Errorf("logged %q %q", log.What, log.Subject)
	}
}

func TestReprocessStopsCarriesOnAtTheShownFigureAndUndoes(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	at := fmt.Sprintf("/api/reprocess/%d", run.ID)
	e.wrote(t, run.ID, e.AlexDoc)
	if body := e.ok(t, 409, "POST", at+"/undo", ""); !strings.Contains(body, `"running"`) {
		t.Errorf("undo while running: %s", body)
	}
	stopped := decodeInto[api.Run](t, e.call(e.Alex, "POST", at+"/stop", nil))
	if stopped.State != "stopped" || stopped.Done != 1 || stopped.Changed != 1 || stopped.Rest == "" {
		t.Fatalf("stopped %+v", stopped)
	}
	if body := e.ok(t, 409, "POST", at+"/carry-on", `{"rest":"$9.00"}`); !strings.Contains(body, `"state":"stopped"`) {
		t.Errorf("another figure: %s", body)
	}
	e.ok(t, 200, "POST", at+"/carry-on", `{"rest":"`+stopped.Rest+`"}`)
	e.ok(t, 200, "POST", at+"/stop", "")
	var changes api.ReprocessChanges
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", at+"/changes?limit=1", "")), &changes); err != nil || changes.Changed != 1 || len(changes.Documents) != 1 {
		t.Errorf("changes %+v %v", changes, err)
	}
	rows := e.activity(t)
	if len(rows) != 1 || rows[0].What != "Filed again by the instruction “Money”" || rows[0].Documents != 1 || rows[0].Who != "Alex" || rows[0].Undo != at+"/undo" {
		t.Fatalf("activity %+v", rows)
	}
	var undone api.UndoRunResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", at+"/undo", "")), &undone); err != nil || undone.Count != 1 || len(undone.Skipped) != 0 || undone.Skipped == nil {
		t.Errorf("undo %+v %v", undone, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE note <> ''`); n != 0 {
		t.Errorf("%d documents still changed", n)
	}
	if rows := e.activity(t); len(rows) != 1 || !rows[0].Undone || rows[0].Undo != "" {
		t.Errorf("after undo %+v", rows)
	}
	e.ok(t, 409, "POST", at+"/undo", "")
	e.ok(t, 404, "POST", "/api/reprocess/999/stop", "")
}

func TestReprocessShowsSomeoneWithLimitedSightOnlyTheirOwn(t *testing.T) {
	e := newReprocessEnv(t)
	e.limit(t)
	run := e.press(t, "Money: amounts in words")
	if run.Documents != 1 || !run.Unseen {
		t.Errorf("started %+v", run)
	}
	whole := e.estimate(t, `{"subjects":[{"rules":["Money: amounts in words"]}]}`)
	if whole.Documents != 1 || !whole.Unseen {
		t.Errorf("estimate %+v", whole)
	}
	e.wrote(t, run.ID, e.AlexDoc, e.SamDoc)
	at := fmt.Sprintf("/api/reprocess/%d", run.ID)
	for _, path := range []string{"/api/reprocess", at + "/changes", "/api/activity"} {
		body := e.ok(t, 200, "GET", path, "")
		if strings.Contains(body, "Sam water bill") || strings.Contains(body, fmt.Sprintf(`"id":%d,"title"`, e.SamDoc)) {
			t.Errorf("%s tells of Sam's document: %s", path, body)
		}
	}
	for _, path := range []string{at + "/stop", at + "/carry-on", at + "/retry"} {
		rec := e.call(e.Alex, "POST", path, strings.NewReader(`{"rest":""}`))
		if strings.Contains(rec.Body.String(), `"changed":2`) || strings.Contains(rec.Body.String(), `"documents":2`) {
			t.Errorf("%s counts Sam's document: %s", path, rec.Body)
		}
	}
	if rows := e.activity(t); len(rows) != 1 || rows[0].Documents != 1 {
		t.Errorf("activity %+v", rows)
	}
	e.ok(t, 200, "POST", at+"/stop", "")
	var undone api.UndoRunResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", at+"/undo", "")), &undone); err != nil || undone.Count != 1 || !undone.Unseen {
		t.Errorf("undo %+v %v", undone, err)
	}
	// All of it is taken back, also what Alex cannot see.
	if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE note <> ''`); n != 0 {
		t.Errorf("%d documents still changed", n)
	}
}

func TestReprocessActivityNamesWhatOnePressDidAndHidesAPressThatChangedNothing(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	if rows := e.activity(t); len(rows) != 0 {
		t.Errorf("a press that changed nothing: %+v", rows)
	}
	got := runWords([]api.Run{
		{Key: "a1", Way: "fill", Name: "Country of issue"},
		{Way: "redo", Rules: []string{"Always write dates and places the long way, whatever the letter"}},
	}, 1)
	if want := "Filled in Country of issue and filed again by the instruction “Always write dates and places the long w…”"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	e.wrote(t, run.ID, e.AlexDoc)
	if rows := e.activity(t); len(rows) != 1 || rows[0].Undo != "" {
		t.Errorf("a running one offers no undo: %+v", rows)
	}
}

func (e *reprocessEnv) count(t *testing.T, q string) int {
	t.Helper()
	var n int
	if err := e.DB.R.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAddingAnInstructionPutsItAtTheTop(t *testing.T) {
	e := newSettingsEnv(t)
	e.putRules(t, 200, newRules("Second")...)
	version := e.rules(t).Version
	add := func(status int, text, version string) string {
		t.Helper()
		return e.ok(t, status, "POST", "/api/rules/add", fmt.Sprintf(`{"text":%q,"version":%q}`, text, version))
	}
	var out api.RulesResponse
	if err := json.Unmarshal([]byte(add(200, " First ", version)), &out); err != nil || out.Added == 0 {
		t.Fatalf("%+v %v", out, err)
	}
	if got := e.rules(t).Rules; len(got) != 2 || got[0].Text != "First" || got[0].ID != out.Added {
		t.Errorf("rules %+v", got)
	}
	add(http.StatusConflict, "Third", version) // read before the first was added
	add(400, "  ", e.rules(t).Version)
	add(400, strings.Repeat("y", 1001), e.rules(t).Version)
	many := make([]string, maxRules)
	for i := range many {
		many[i] = fmt.Sprintf("Rule %d", i)
	}
	e.putRules(t, 200, newRules(many...)...)
	if body := add(http.StatusConflict, "One too many", e.rules(t).Version); !strings.Contains(body, `"full"`) {
		t.Errorf("full: %s", body)
	}
}

// logged is what the security log says of reprocessing, oldest first.
func (e *reprocessEnv) logged(t *testing.T) []string {
	t.Helper()
	rows, err := e.DB.R.Query(`SELECT (detail ->> 'action') || ' ' || (detail ->> 'figure') FROM security_log
		WHERE detail ->> 'setting' = 'reprocess' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReprocessIsLoggedOnlyWhenARunChanges(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	at := fmt.Sprintf("/api/reprocess/%d", run.ID)
	e.ok(t, 200, "POST", at+"/carry-on", `{"rest":"made up by the caller"}`)
	e.ok(t, 200, "POST", at+"/stop", "")
	e.ok(t, 200, "POST", at+"/stop", "")
	if got := e.logged(t); len(got) != 2 || !strings.HasPrefix(got[0], "started ") || !strings.HasPrefix(got[1], "stopped") {
		t.Errorf("logged %q", got)
	}
}

func TestReprocessLogsASumUnderACentAsThat(t *testing.T) {
	e := newReprocessEnv(t)
	e.perDocument = 1
	e.press(t, "Money: amounts in words")
	if got := e.logged(t); len(got) != 1 || got[0] != "started less than $0.01" {
		t.Errorf("logged %q", got)
	}
}

func TestReprocessRefusesAnAgreementThatNoLongerHolds(t *testing.T) {
	e := newReprocessEnv(t)
	rules := decodeInto[api.RulesResponse](t, e.call(e.Alex, "GET", "/api/rules", nil))
	e.ok(t, 200, "POST", "/api/rules/add", `{"text":"Money: amounts in words","version":"`+rules.Version+`"}`)
	const subjects = `"subjects":[{"rules":["Money: amounts in words"]}]`
	agreed := e.estimate(t, "{"+subjects+"}").Agreed
	e.perDocument *= 10
	body := e.ok(t, 409, "POST", "/api/reprocess", "{"+subjects+`,"agreed":"`+agreed+`"}`)
	if !strings.Contains(body, "estimate_changed") || e.count(t, `SELECT COUNT(*) FROM reprocess_runs`) != 0 {
		t.Errorf("started on an old agreement: %s", body)
	}
}

// blind takes from Alex the right to view documents, keeping that to manage settings.
func (e *reprocessEnv) blind(t *testing.T) {
	t.Helper()
	e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Alex group'`, int(authz.View))
}

func TestReprocessWorksForAManagerWithoutViewAndTellsThemOfNoDocument(t *testing.T) {
	e := newReprocessEnv(t)
	e.blind(t)
	run := e.press(t, "Money: amounts in words")
	at := fmt.Sprintf("/api/reprocess/%d", run.ID)
	e.wrote(t, run.ID, e.AlexDoc)
	silent := func(what, body string) {
		t.Helper()
		var got struct {
			Runs []api.Run
			api.Run
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("%s: %s: %v", what, body, err)
		}
		for _, r := range append(got.Runs, got.Run) {
			if r.Documents != 0 || r.Done != 0 || r.Changed != 0 || r.Empty != 0 || r.Unanswered != 0 || r.ID != 0 && !r.Unseen {
				t.Errorf("%s counts documents: %+v", what, r)
			}
		}
	}
	if run.Documents != 0 || !run.Unseen {
		t.Errorf("started %+v", run)
	}
	if est := e.estimate(t, `{"subjects":[{"rules":["Money: amounts in words"]}]}`); est.Documents != 0 || !est.Unseen {
		t.Errorf("estimate %+v", est)
	}
	silent("the list", e.ok(t, 200, "GET", "/api/reprocess", ""))
	stopped := decodeInto[api.Run](t, e.call(e.Alex, "POST", at+"/stop", nil))
	if stopped.State != "stopped" {
		t.Fatalf("stopped %+v", stopped)
	}
	silent("the list of a stopped run", e.ok(t, 200, "GET", "/api/reprocess", ""))
	silent("carry on", e.ok(t, 200, "POST", at+"/carry-on", `{"rest":"`+stopped.Rest+`"}`))
	silent("stop", e.ok(t, 200, "POST", at+"/stop", ""))
	if got := e.logged(t); len(got) != 4 || !strings.HasPrefix(got[0], "started ") {
		t.Errorf("logged %q", got)
	}
}

func TestReprocessChangesAndUndoTellAManagerWithoutViewOfNoDocument(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	at := fmt.Sprintf("/api/reprocess/%d", run.ID)
	e.wrote(t, run.ID, e.AlexDoc, e.SamDoc)
	e.ok(t, 200, "POST", at+"/stop", "")
	e.blind(t)
	for _, c := range [][2]string{{"GET", at + "/changes"}, {"POST", at + "/undo"}} {
		rec := e.call(e.Alex, c[0], c[1], nil)
		if rec.Code != http.StatusNotFound || rec.Body.String() != "{\"error\":\"not found\"}\n" {
			t.Errorf("%s: %d %s", c[1], rec.Code, rec.Body)
		}
	}
}

func TestActivityOfRunsCountsNothingForAReaderWithoutView(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	e.wrote(t, run.ID, e.AlexDoc)
	rows, err := e.D.runChanges(context.Background(), authz.Principal{UserID: e.Alex, Perms: authz.ManageSettings, AllCollections: true})
	if err != nil || len(rows) != 0 {
		t.Errorf("rows %+v, %v", rows, err)
	}
}

func TestUndoingARunNamesATrashedDocumentOnlyToWhoSeesTheTrash(t *testing.T) {
	for _, sees := range []bool{true, false} {
		e := newReprocessEnv(t)
		e.limit(t)
		run := e.press(t, "Money: amounts in words")
		at := fmt.Sprintf("/api/reprocess/%d", run.ID)
		e.wrote(t, run.ID, e.AlexDoc)
		e.ok(t, 200, "POST", at+"/stop", "")
		// Changed since, so the undo leaves it and lists it.
		e.exec(t, `INSERT INTO history (document_id, at, field, old, new) VALUES (?, 3, 'note', '"x"', '"y"')`, e.AlexDoc)
		e.exec(t, `UPDATE documents SET trashed_at = 3 WHERE id = ?`, e.AlexDoc)
		if !sees {
			e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Alex group'`, int(authz.Trash|authz.Restore|authz.EmptyTrash))
		}
		var want int64
		if sees {
			want = e.AlexDoc
		}
		got := decodeInto[api.UndoRunResponse](t, e.call(e.Alex, "POST", at+"/undo", nil))
		if len(got.Skipped) != 1 || got.Skipped[0].ID != want || got.Skipped[0].Why != "a later change replaced this one" {
			t.Errorf("sees the Trash %v: %+v", sees, got.Skipped)
		}
	}
}

func TestActivityDoesNotSayARunThatChangedNothingFiledAnything(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	e.ok(t, 200, "POST", fmt.Sprintf("/api/reprocess/%d/stop", run.ID), "")
	check := func(want string) {
		t.Helper()
		if rows := e.activity(t); len(rows) != 1 || rows[0].What != want || rows[0].Documents != 0 {
			t.Errorf("activity %+v, want %q", rows, want)
		}
	}
	check("Stopped filing again by the instruction “Money”")
	// Ended with a document to try again.
	e.exec(t, `UPDATE reprocess_runs SET state = 'ended', why = '' WHERE id = ?`, run.ID)
	e.exec(t, `UPDATE reprocess_documents SET state = 'unanswered' WHERE run_id = ?`, run.ID)
	check("Started filing again by the instruction “Money”")
}
