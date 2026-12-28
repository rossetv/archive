package test

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/settings"
)

// atFullPrice has the runs call one by one, since the fake has no batch routes.
func (r *rig) atFullPrice(t *testing.T) {
	t.Helper()
	must(t, r.app.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO no_half_price (provider, model, at) VALUES ('openai', 'fake-model', ?)`, time.Now().Unix())
		return err
	}))
}

// countries answers the box with a new attribute, and names the country of any
// document that says Galway or Cork.
func countries(c *client, onCork func()) {
	c.r.ai.set(func() {
		c.r.ai.filing = func(input string) map[string]any {
			if strings.Contains(input, "A household says in its own words") {
				return map[string]any{"cannot": "", "question": "", "answers": []string{}, "instruction": "",
					"attribute": map[string]string{"do": "add", "key": "", "name": "Country of issue", "kind": "one", "rule": "The country that issued it."}}
			}
			f := defaultFiling()
			f["a13"] = ""
			switch {
			case strings.Contains(input, "Galway"):
				f["a13"] = "Ireland"
			case strings.Contains(input, "Cork"):
				if onCork != nil {
					onCork()
				}
				f["a13"] = "Ireland"
			}
			return f
		}
	})
}

// addSuggested asks the box for the attribute and adds what it suggests.
func (c *client) addSuggested(t *testing.T) string {
	t.Helper()
	var s api.Suggestion
	c.send("POST", "/api/rule-request", api.RuleRequest{Text: "I want all documents to have an attribute with their country of issue"}).want(t, 200).into(t, &s)
	if s.Attribute == nil || s.Attribute.Do != "add" {
		t.Fatalf("suggested %+v", s)
	}
	var a api.SettingsAttribute
	c.send("POST", "/api/attributes", api.NewAttributeRequest{Name: s.Attribute.Name, Kind: s.Attribute.Kind, Rule: s.Attribute.Rule}).want(t, 200).into(t, &a)
	return a.Key
}

func (c *client) estimateRun(t *testing.T, key string) api.Estimate {
	t.Helper()
	var e api.Estimate
	c.send("POST", "/api/reprocess/estimate", api.EstimateRequest{Subjects: []api.ReprocessSubject{{Key: key, Way: "fill"}}}).want(t, 200).into(t, &e)
	return e
}

func (c *client) startRun(t *testing.T, key string) api.Run {
	t.Helper()
	var out api.RunsResponse
	e := c.estimateRun(t, key)
	c.send("POST", "/api/reprocess", api.ReprocessRequest{Subjects: []api.ReprocessSubject{{Key: key, Way: "fill"}}, Agreed: e.Agreed}).want(t, 200).into(t, &out)
	return out.Runs[0]
}

func (c *client) run(t *testing.T) api.Run {
	t.Helper()
	var out api.RunsResponse
	c.get("/api/reprocess").want(t, 200).into(t, &out)
	if len(out.Runs) != 1 {
		t.Fatalf("runs %+v", out.Runs)
	}
	return out.Runs[0]
}

func TestAttributeCountryOfIssueFilledOnFiledDocumentsAndUndone(t *testing.T) {
	t.Parallel()
	r, web := newAlex(t)
	issued := web.file(t, "Passport issued at Galway", nil)
	plain := web.file(t, "Receipt from a shop", nil)
	typed := web.file(t, "Permit issued at Galway by the county", nil)
	countries(web, nil)
	key := web.addSuggested(t)
	web.send("PATCH", "/api/documents/"+itoa(typed.ID), api.PatchRequest{Attributes: map[string]api.AttributeChange{key: {Ref: &api.SetRef{Name: "Spain"}}}}).want(t, 200)
	r.atFullPrice(t)

	if e := web.estimateRun(t, key); e.Documents != 2 || e.Rate != "full" || e.Cost != "" && e.Known == false {
		t.Fatalf("estimate %+v", e)
	}
	web.startRun(t, key)
	poll(t, "the run to end", func() bool { return web.run(t).State == "ended" })

	got := web.run(t)
	if got.Done != 2 || got.Changed != 1 || got.Empty != 1 {
		t.Errorf("run %+v", got)
	}
	for id, want := range map[int64]string{issued.ID: "Ireland", plain.ID: "", typed.ID: "Spain"} {
		if d := web.document(t, id); name(d, key) != want {
			t.Errorf("document %d: %q, want %q", id, name(d, key), want)
		}
	}
	if d := web.document(t, issued.ID); d.Title != issued.Title || d.Date != issued.Date {
		t.Errorf("more than the attribute changed: %+v", d)
	}
	rows := web.changes(t)
	if rows[0].What != "Filled in Country of issue" || rows[0].Documents != 1 {
		t.Fatalf("Activity %+v", rows[0])
	}
	web.send("POST", rows[0].Undo, nil).want(t, 200)
	if d := web.document(t, issued.ID); name(d, key) != "" {
		t.Errorf("after undo %q", name(d, key))
	}
	if d := web.document(t, typed.ID); name(d, key) != "Spain" {
		t.Errorf("the undo took back %q set by hand", name(d, key))
	}
}

func TestAttributeForNewDocumentsOnlySendsNothingFiled(t *testing.T) {
	t.Parallel()
	r, web := newAlex(t)
	old := web.file(t, "Passport issued at Galway", nil)
	countries(web, nil)
	var mark int
	r.ai.set(func() { mark = len(r.ai.inputs) })
	key := web.addSuggested(t)

	ids := web.upload(t, map[string][]byte{"new.pdf": pdfOf("Another passport issued at Galway for your records and our files, with thanks")})
	fresh := web.settled(t, ids[0])

	if name(fresh, key) != "Ireland" {
		t.Errorf("the new one got %q", name(fresh, key))
	}
	if d := web.document(t, old.ID); name(d, key) != "" {
		t.Errorf("the filed one got %q", name(d, key))
	}
	var out api.RunsResponse
	web.get("/api/reprocess").want(t, 200).into(t, &out)
	r.ai.mu.Lock()
	defer r.ai.mu.Unlock()
	for _, in := range r.ai.inputs[mark:] {
		if strings.Contains(in, "Passport issued at Galway") && !strings.Contains(in, "Another passport") {
			t.Error("a filed document was sent")
		}
	}
	if len(out.Runs) != 0 {
		t.Errorf("runs %+v", out.Runs)
	}
}

func TestAttributeRunStoppedKeepsWhatItDidAndUndoesAll(t *testing.T) {
	t.Parallel()
	r, web := newAlex(t)
	first := web.file(t, "Passport issued at Galway", nil)
	second := web.file(t, "Licence issued at Cork", nil)
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	var armed bool
	countries(web, func() {
		if armed {
			once.Do(func() { close(reached) })
			<-release
		}
	})
	key := web.addSuggested(t)
	r.atFullPrice(t)
	armed = true
	run := web.startRun(t, key)
	<-reached

	var stopped api.Run
	web.send("POST", "/api/reprocess/"+itoa(run.ID)+"/stop", nil).want(t, 200).into(t, &stopped)
	free()
	if stopped.State != "stopped" || stopped.Changed != 1 || stopped.Done != 1 {
		t.Fatalf("stopped %+v", stopped)
	}
	var changes api.ReprocessChanges
	web.get("/api/reprocess/"+itoa(run.ID)+"/changes").want(t, 200).into(t, &changes)
	if len(changes.Documents) != 1 || changes.Documents[0].ID != first.ID || changes.Documents[0].Changes[0].After != "Ireland" {
		t.Errorf("changes %+v", changes)
	}
	var undone api.UndoRunResponse
	web.send("POST", "/api/reprocess/"+itoa(run.ID)+"/undo", nil).want(t, 200).into(t, &undone)
	if undone.Count != 1 {
		t.Errorf("undid %+v", undone)
	}
	for _, id := range []int64{first.ID, second.ID} {
		if d := web.document(t, id); name(d, key) != "" {
			t.Errorf("document %d holds %q", id, name(d, key))
		}
	}
	if rows := web.changes(t); !rows[0].Undone {
		t.Errorf("Activity %+v", rows[0])
	}
}

func TestAttributeCostNotKnownIsSaidBeforeAnythingStarts(t *testing.T) {
	t.Parallel()
	r, web := newAlex(t)
	web.file(t, "Passport issued at Galway", nil)
	countries(web, nil)
	var before int
	r.ai.set(func() { before = len(r.ai.inputs) })

	var e api.Estimate
	web.send("POST", "/api/reprocess/estimate", api.EstimateRequest{Subjects: []api.ReprocessSubject{
		{Draft: &api.ReprocessDraft{Name: "Country of issue", Kind: "one", Rule: "The country that issued it."}}}}).want(t, 200).into(t, &e)

	if e.Known || e.Cost != "" || e.Tokens <= 0 || e.Documents != 1 {
		t.Errorf("estimate %+v", e)
	}
	_, after := r.ai.counts()
	if after != before {
		t.Errorf("the estimate asked the AI %d times", after-before)
	}
}

func TestAttributeSweepWithoutAKeyAnInstructionIsAddedAsWritten(t *testing.T) {
	t.Parallel()
	r := newRig(t, rigOpts{bare: true})
	must(t, r.app.Settings.Put(t.Context(), settings.KeyPublicURL, publicURL))
	web := r.signedIn(r.person("Alex", "alex@example.com", admin, true))
	var rules api.RulesResponse
	web.get("/api/rules").want(t, 200).into(t, &rules)

	web.send("POST", "/api/rule-request", api.RuleRequest{Text: "Keep titles short"}).want(t, 409)
	var added api.RulesResponse
	web.send("POST", "/api/rules/add", api.AddRuleRequest{Text: "Keep titles short", Version: rules.Version}).want(t, 200).into(t, &added)

	if len(added.Rules) == 0 || added.Rules[0].Text != "Keep titles short" || added.Added == 0 {
		t.Errorf("rules %+v", added)
	}
	subjects := []api.ReprocessSubject{{Rules: []string{"Keep titles short"}}}
	var e api.Estimate
	web.send("POST", "/api/reprocess/estimate", api.EstimateRequest{Subjects: subjects}).want(t, 200).into(t, &e)
	if !e.NoKey {
		t.Errorf("estimate %+v", e)
	}
	var refused api.Error
	web.send("POST", "/api/reprocess", api.ReprocessRequest{Subjects: subjects, Agreed: e.Agreed}).want(t, 409).into(t, &refused)
	if refused.Error != "no_key" {
		t.Errorf("refused %+v", refused)
	}
	if r.ai.requests != 0 {
		t.Errorf("%d requests to the AI", r.ai.requests)
	}
}
