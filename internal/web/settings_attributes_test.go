package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/taxonomy"
)

const trashPerms = authz.Trash | authz.Restore | authz.EmptyTrash

// attrEnv serves the document and the settings routes to Alex, who here sees
// every collection.
type attrEnv struct{ *docsEnv }

func newAttrEnv(t *testing.T) *attrEnv {
	t.Helper()
	e := &attrEnv{newDocsEnv(t)}
	e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
	areas := e.D.Areas()
	areas.Settings = SettingsArea(SettingsDeps{DB: e.DB, Auth: e.Auth, Store: e.Settings, Taxonomy: e.D.Taxonomy,
		Attributes: e.D.Attributes, Health: health.New(), Log: seclog.New(e.DB)})
	areas.Session = SessionArea(SessionDeps{AuthDeps: AuthDeps{Auth: e.Auth, Settings: e.Settings}})
	e.H = newSweepServer(e.sweepFixture, Routes(areas))
	return e
}

// ok calls as Alex, wants the status and returns the answer.
func (e *attrEnv) ok(t *testing.T, want int, method, path, body string) string {
	t.Helper()
	rec := e.call(e.Alex, method, path, strings.NewReader(body))
	if rec.Code != want {
		t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, rec.Code, rec.Body, want)
	}
	return rec.Body.String()
}

func (e *attrEnv) add(t *testing.T, name, kind string) string {
	t.Helper()
	rec := e.json(e.Alex, "POST", "/api/attributes", api.NewAttributeRequest{Name: name, Kind: kind, Rule: "The " + name + " of it."})
	if rec.Code != http.StatusOK {
		t.Fatalf("add %s: %d %s", name, rec.Code, rec.Body)
	}
	return decodeInto[api.SettingsAttribute](t, rec).Key
}

func (e *attrEnv) write(t *testing.T, key, text string) {
	t.Helper()
	e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), fmt.Sprintf(`{"attributes":{%q:{"text":%q}}}`, key, text))
}

func (e *attrEnv) exists(t *testing.T, key string) bool {
	t.Helper()
	return strings.Contains(e.ok(t, 200, "GET", "/api/attributes", ""), `"key":"`+key+`"`)
}

func TestAnAttributeIsDeletedOnlyAfterItsDocumentsAreShown(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.write(t, key, "green")
	body := e.ok(t, 409, "DELETE", "/api/attributes/"+key, "")
	if !strings.Contains(body, `"error":"1 document has values in Colour"`) || !strings.Contains(body, `"documents":1`) || !e.exists(t, key) {
		t.Fatalf("unconfirmed delete: %s, still there %t", body, e.exists(t, key))
	}
	e.ok(t, 204, "DELETE", "/api/attributes/"+key+"?confirm=1", "")
	if e.exists(t, key) {
		t.Error("still there after the confirmed delete")
	}
}

func TestTheUndoOfAnAddWithValuesWaitsForAConfirmation(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.write(t, key, "green")
	act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	if act.People == nil || len(act.People.Rows) != 1 || act.People.Rows[0].What != "Added the attribute ‘Colour’" || act.People.Rows[0].Who == "" {
		t.Fatalf("people: %+v", act.People)
	}
	undo := act.People.Rows[0].Undo
	body := e.ok(t, 409, "POST", undo, "")
	if !strings.Contains(body, `"impact":{"documents":1`) || !e.exists(t, key) {
		t.Fatalf("unconfirmed undo: %s", body)
	}
	if body = e.ok(t, 200, "POST", undo, `{"confirm":true}`); !strings.Contains(body, "Deleted the attribute ‘Colour’") || e.exists(t, key) {
		t.Errorf("confirmed undo: %s", body)
	}
}

// blindToTrash takes from Alex what lets somebody see the Trash.
func (e *attrEnv) blindToTrash(t *testing.T) {
	t.Helper()
	e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Alex group'`, int(trashPerms))
}

func TestWhoeverSeesNoTrashIsNotToldWhatItHoldsAndCanStillUndoAnAdd(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.write(t, key, "green")
	trashed := e.addDoc(t, e.Alex, e.AlexCol, "Gas bill", "application/pdf", strings.Repeat("e", 64))
	e.ok(t, 200, "PATCH", docPath(trashed, ""), fmt.Sprintf(`{"attributes":{%q:{"text":"red"}}}`, key))
	e.trashDoc(t, trashed)
	e.blindToTrash(t)
	act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	undo := act.People.Rows[0].Undo
	for _, got := range []string{e.ok(t, 409, "DELETE", "/api/attributes/"+key, ""), e.ok(t, 409, "POST", undo, "")} {
		if !strings.Contains(got, `"documents":1`) || strings.Contains(got, "in_trash") || !strings.Contains(got, "may be more in the Trash") {
			t.Errorf("%s", got)
		}
	}
	e.ok(t, 200, "POST", undo, `{"confirm":true}`)
}

func TestTheCountOfADeleteIsNotShownToWhoeverSeesNoTrash(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.write(t, key, "green")
	e.trashDoc(t, e.AlexDoc)
	e.ok(t, 204, "DELETE", "/api/attributes/"+key+"?confirm=1", "")
	deleted := func() int {
		act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
		return act.People.Rows[0].Documents
	}
	if got := deleted(); got != 1 {
		t.Fatalf("with the Trash: %d", got)
	}
	e.blindToTrash(t)
	if got := deleted(); got != 0 {
		t.Errorf("without the Trash: %d", got)
	}
}

func TestSettingsCountsTheCollectionsItMayNotName(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, fmt.Sprintf(`{"everywhere":false,"collections":[%d,%d]}`, e.AlexCol, e.SamCol))
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	got := e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"ask":true}`)
	if !strings.Contains(got, fmt.Sprintf(`"collections":[%d]`, e.AlexCol)) || !strings.Contains(got, `"other_collections":1`) {
		t.Errorf("%s", got)
	}
}

func TestAWriteToAnAttributeThatIsOffSaysSo(t *testing.T) {
	e := newAttrEnv(t)
	e.ok(t, 200, "PATCH", "/api/attributes/sender", `{"on":false}`)
	body := e.ok(t, 400, "PATCH", docPath(e.AlexDoc, ""), `{"sender":{"name":"Acme Energy"}}`)
	if !strings.Contains(body, "“Sender” is off") {
		t.Errorf("%s", body)
	}
	e.ok(t, 404, "GET", "/api/values/sender", "")
}

func TestSettingsRefusalsAreSaidAndRuleChecksWantAName(t *testing.T) {
	e := newAttrEnv(t)
	if body := e.ok(t, 400, "POST", "/api/attributes", `{"name":"Title","kind":"text","rule":"x"}`); strings.Contains(body, "invalid request") {
		t.Errorf("add: %s", body)
	}
	e.ok(t, 400, "POST", "/api/attributes/check", `{"name":"","kind":"text","rule":"x"}`)
	e.ok(t, 404, "GET", "/api/attributes/nothing/impact", "")
	// With no AI set up there is nothing to ask.
	e.ok(t, 409, "POST", "/api/attributes/check", `{"name":"Trip","kind":"text","rule":"The trip."}`)
}

func TestMeTellsOfTheAttributesThePersonHearsOf(t *testing.T) {
	e := newAttrEnv(t)
	limited := e.add(t, "Secret thing", "text")
	e.ok(t, 200, "PATCH", "/api/attributes/"+limited, fmt.Sprintf(`{"everywhere":false,"collections":[%d]}`, e.AlexCol))
	everywhere := e.add(t, "Colour", "text")
	// Sam has no settings and sees only his own collection.
	me := e.call(e.Sam, "GET", "/api/me", nil).Body.String()
	if !strings.Contains(me, `"key":"`+everywhere+`"`) || strings.Contains(me, "Secret thing") {
		t.Errorf("Sam before a value: %s", me)
	}
	// A value on a document he sees makes him hear of it.
	e.write(t, limited, "green")
	e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), fmt.Sprintf(`{"collection":%d}`, e.SamCol))
	me = e.call(e.Sam, "GET", "/api/me", nil).Body.String()
	if !strings.Contains(me, `"name":"Secret thing"`) || !strings.Contains(me, `"collections":[]`) {
		t.Errorf("Sam with a value: %s", me)
	}
}

func TestTheFiltersOfAnOffAttributeAreLeftOut(t *testing.T) {
	e := newAttrEnv(t)
	e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), `{"add_tags":[{"name":"tax"}]}`)
	if body := e.ok(t, 200, "GET", "/api/documents?tag=999999", ""); strings.Contains(body, alexTitle) {
		t.Fatalf("the filter did nothing: %s", body)
	}
	e.ok(t, 200, "PATCH", "/api/attributes/tag", `{"on":false}`)
	if body := e.ok(t, 200, "GET", "/api/documents?tag=999999", ""); !strings.Contains(body, alexTitle) {
		t.Errorf("an off filter still applies: %s", body)
	}
}

// account makes an account with two IDs on Alex's document, of which the second
// is printed on another, in Alex's collection.
func (e *attrEnv) account(t *testing.T) (other int64) {
	t.Helper()
	other = e.addDoc(t, e.Alex, e.AlexCol, "Gas bill", "application/pdf", strings.Repeat("d", 64))
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'account'`)
	e.exec(t, `INSERT INTO attribute_values (id, attribute_id, name) SELECT 9001, id, 'Flat' FROM attributes WHERE key = 'account'`)
	e.exec(t, `INSERT INTO attribute_ids (attribute_id, value_id, shown, norm)
		SELECT id, 9001, '1234 5678', '12345678' FROM attributes WHERE key = 'account'
		UNION ALL SELECT id, 9001, 'AE-20417', 'AE20417' FROM attributes WHERE key = 'account'`)
	for doc, printed := range map[int64]string{e.AlexDoc: "1234 5678", other: "AE-20417"} {
		e.exec(t, `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) SELECT ?, id, 9001, 1, ? FROM attributes WHERE key = 'account'`, doc, printed)
	}
	return other
}

func TestAnIDThatDocumentsPrintComesOffOnlyAfterAYes(t *testing.T) {
	e := newAttrEnv(t)
	other := e.account(t)
	const path = "/api/taxonomy/account/9001/ids"
	const body = `{"id":"AE-20417"}`
	on := func(doc int64) (account int64) {
		t.Helper()
		if err := e.D.DB.R.QueryRow(`SELECT value_id FROM document_values WHERE document_id = ? AND value_id >= 9001`, doc).Scan(&account); err != nil {
			t.Fatal(err)
		}
		return account
	}
	asked := func() api.IDRefusal {
		t.Helper()
		var out api.IDRefusal
		if err := json.Unmarshal([]byte(e.ok(t, 409, "DELETE", path, body)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := asked().Impact; got.Documents != 1 || !slices.Equal(got.Samples, []string{"Gas bill"}) {
		t.Errorf("asked %+v", got)
	}
	// Whoever may not see the Trash is told no number of it, nor a title.
	e.trashDoc(t, other)
	e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Alex group'`, int(trashPerms))
	if got := asked().Impact; got.Documents != 0 || got.InTrash != 0 || len(got.Samples) != 0 {
		t.Errorf("told of the Trash: %+v", got)
	}
	if on(other) != 9001 {
		t.Fatal("moved without a yes")
	}

	e.ok(t, 200, "DELETE", path+"?confirm=1", body)
	moved := on(other)
	if moved == 9001 {
		t.Fatal("the document stayed")
	}
	// A document that carries the ID from now on is on the new account.
	e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), `{"attributes":{"account":{"id":"AE-20417"}}}`)
	if got := on(e.AlexDoc); got != moved {
		t.Errorf("filed on %d, want %d", got, moved)
	}
}

func TestAChangeToAnAccountTheReaderMayNotKnowNamesNoAccount(t *testing.T) {
	e := newAttrEnv(t)
	e.account(t)
	// Somebody else's change: one's own names are told.
	robin := authz.Principal{UserID: e.Robin, AllCollections: true, Perms: authz.View | authz.ManageSettings | trashPerms}
	if _, _, err := e.D.Taxonomy.Rename(context.Background(), robin, "account", 9001, "Flat electricity"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"1234 5678", "AE-20417"} {
		e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id IN (SELECT document_id FROM document_values WHERE printed = ?)`, d)
	}
	e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Alex group'`, int(trashPerms))
	act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	if act.People == nil || len(act.People.Rows) != 1 || act.People.Rows[0].What != "Renamed an account" {
		t.Errorf("%+v", act.People)
	}
}

func TestActivityWordsTheChangesOfAddedAttributes(t *testing.T) {
	e := newAttrEnv(t)
	colour, size := e.add(t, "Colour", "text"), e.add(t, "Size", "text")
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	text := func(s string) api.AttributeChange { return api.AttributeChange{Text: &s} }
	edit := func(req api.PatchRequest) {
		t.Helper()
		if _, _, err := e.D.Store.EditAsOne(context.Background(), claude, e.AlexDoc, req); err != nil {
			t.Fatal(err)
		}
	}
	says := func(want string) {
		t.Helper()
		got := whats(e.claudeRows(t, e.Alex))
		if !strings.Contains(got, want) {
			t.Errorf("%s\nwant %s", got, want)
		}
	}
	edit(api.PatchRequest{Attributes: map[string]api.AttributeChange{colour: text("green"), size: text("big")}})
	says("Changed the Colour and Size of ‘" + alexTitle + "’")
	edit(api.PatchRequest{Collection: &e.SamCol, Attributes: map[string]api.AttributeChange{colour: text("red")}})
	says("Moved ‘" + alexTitle + "’ to ‘Sam household’, and changed its Colour")

	e.ok(t, 200, "PATCH", "/api/attributes/"+size, `{"name":"Height"}`)
	says("Changed the Colour and Height of")
	e.ok(t, 200, "PATCH", "/api/attributes/"+colour, `{"on":false}`)
	says("Set Height to ‘big’")
	says("Moved ‘" + alexTitle + "’ to ‘Sam household’ [")
	if got := whats(e.claudeRows(t, e.Alex)); strings.Contains(got, "Colour") {
		t.Errorf("an attribute that is off is named: %s", got)
	}
}

func TestPlacesSaysWhereAnIDStands(t *testing.T) {
	e := newAttrEnv(t)
	e.account(t)
	data := []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n" +
		"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Contents 4 0 R/Resources<</Font<</F1 5 0 R>>>>>>endobj\n" +
		"4 0 obj<</Length 44>>stream\nBT /F1 18 Tf 50 700 Td (1234 5678) Tj ET\nendstream endobj\n" +
		"5 0 obj<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n")
	sha, _, err := e.D.Files.Put(context.Background(), bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE documents SET sha256 = ? WHERE id = ?`, sha, e.AlexDoc)
	e.exec(t, `INSERT OR REPLACE INTO pages (document_id, page, text, source) VALUES (?, 1, '1234 5678', 'layer')`, e.AlexDoc)
	got := decodeInto[api.PlacesResponse](t, e.call(e.Alex, "GET", alexDocPath(e.sweepFixture, "/places"), nil))
	if len(got.Places) != 1 || got.Places[0].Key != "account" || got.Places[0].Page != 1 || got.Places[0].Box.W <= 0 {
		t.Errorf("places: %+v", got)
	}
}

func TestNoChangeListedCountsDocumentsForWhoeverSeesNoTrash(t *testing.T) {
	e := newAttrEnv(t)
	ctx := context.Background()
	key := e.add(t, "Colour", "text")
	e.write(t, key, "green")
	bill := e.addDoc(t, e.Alex, e.AlexCol, "Gas bill", "application/pdf", strings.Repeat("e", 64))
	byHand, byClaude := e.sender(t, e.AlexDoc, "Acme Energy"), e.sender(t, bill, "Umbrella Bank")
	e.trashDoc(t, e.AlexDoc)
	e.trashDoc(t, bill)
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	claude.AllCollections = true
	person := claude
	person.ViaClaude = false
	if err := e.D.Taxonomy.Delete(ctx, person, taxonomy.Sender, byHand); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Taxonomy.Delete(ctx, claude, taxonomy.Sender, byClaude); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 204, "DELETE", "/api/attributes/"+key+"?confirm=1", "")
	act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	deleted := slices.IndexFunc(act.People.Rows, func(r api.ChangeRow) bool { return strings.HasPrefix(r.What, "Deleted the attribute") })
	e.ok(t, 200, "POST", act.People.Rows[deleted].Undo, "")

	counts := func() (out []string) {
		act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
		for _, r := range act.People.Rows {
			if r.Documents != 0 {
				out = append(out, r.What)
			}
		}
		for _, r := range e.claudeRows(t, e.Alex) {
			if r.Documents != 0 {
				out = append(out, r.What)
			}
		}
		return out
	}
	// The delete, its undo and a list change by a person, and one by Claude.
	if got := counts(); len(got) != 4 {
		t.Fatalf("with the Trash, counted: %q", got)
	}
	e.blindToTrash(t)
	if got := counts(); got != nil {
		t.Errorf("without the Trash, counted: %q", got)
	}
}

func TestASaveOfARuleMadeFromAnOlderOneIsRefused(t *testing.T) {
	e := newAttrEnv(t)
	path := "/api/attributes/" + e.add(t, "Trip", "text")
	stale := func(body string) {
		t.Helper()
		if got := e.ok(t, 409, "PATCH", path, body); !strings.Contains(got, `"stale":true`) {
			t.Errorf("refusal: %s", got)
		}
	}
	e.ok(t, 200, "PATCH", path, `{"rule":"Theirs.","rule_was":"The Trip of it."}`)
	stale(`{"rule":"Mine.","rule_was":"The Trip of it."}`)
	stale(`{"rule":"Mine.","rule_was":"The Trip of it."}`)
	if body := e.ok(t, 200, "GET", "/api/attributes", ""); !strings.Contains(body, `"rule":"Theirs."`) {
		t.Errorf("the other's rule is gone: %s", body)
	}
	// Another setting or the name changing is no reason, nor is sending the rule that stands, or a request
	// that does not say what it was made from.
	e.ok(t, 200, "PATCH", path, `{"ask":true,"name":"Journey"}`)
	e.ok(t, 200, "PATCH", path, `{"rule":" Theirs. ","rule_was":"The Trip of it."}`)
	e.ok(t, 200, "PATCH", path, `{"rule":"Ours.","rule_was":"Theirs."}`)
	e.ok(t, 200, "PATCH", path, `{"rule":"Anyone's."}`)
	e.ok(t, 200, "PATCH", path, `{"on":false}`)
	stale(`{"rule":"Mine.","rule_was":"Ours."}`)
	e.ok(t, 204, "DELETE", path+"?confirm=1", "")
	stale(`{"rule":"Mine.","rule_was":"Anyone's."}`)
}

func TestOriginIsShownWithItsValuesAndADeletedAttributeComesBackByKey(t *testing.T) {
	e := newAttrEnv(t)
	list := decodeInto[api.AttributesResponse](t, e.call(e.Alex, "GET", "/api/attributes", nil))
	i := slices.IndexFunc(list.Attributes, func(a api.SettingsAttribute) bool { return a.Key == "origin" })
	if i < 0 || !list.Attributes[i].ByArchive || len(list.Attributes[i].Values) != 2 || list.Attributes[i].Values[0].Name != "Digital-born" {
		t.Fatalf("origin listed as %+v", list.Attributes)
	}
	e.ok(t, 400, "PATCH", "/api/attributes/origin", `{"rule":"Say which."}`)
	e.ok(t, 400, "POST", "/api/attributes/origin/merge", `{"into":"type"}`)
	e.ok(t, 400, "POST", "/api/attributes/check", `{"key":"origin","name":"Origin","kind":"one","rule":"Say which."}`)

	key := e.add(t, "Colour", "text")
	e.write(t, key, "green")
	e.ok(t, 204, "DELETE", "/api/attributes/"+key+"?confirm=1", "")
	back := decodeInto[api.SettingsAttribute](t, e.call(e.Alex, "POST", "/api/attributes/put-back", strings.NewReader(`{"key":"`+key+`"}`)))
	if back.Name != "Colour" || back.Documents != 1 {
		t.Errorf("put back %+v", back)
	}
	e.ok(t, 404, "POST", "/api/attributes/put-back", `{"key":"`+key+`"}`)
}

func TestARuleTooLongForAListIsCutAtAWordAndSaysSo(t *testing.T) {
	long := "The country of the authority or company that issued the document, by its everyday English name."
	for rule, want := range map[string]string{
		long:                   "The country of the authority or company that issued the document, by its…",
		"The car it is about.": "The car it is about.",
	} {
		if got := apiAttribute(attributes.Attribute{Rule: rule}).Line; got != want {
			t.Errorf("the line of %q is %q, want %q", rule, got, want)
		}
	}
}
