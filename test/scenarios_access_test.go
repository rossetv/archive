package test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/maintenance"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/web"
)

// exec runs one statement on the database, for fixtures the screens cannot make.
func (r *rig) exec(q string, args ...any) int64 {
	r.t.Helper()
	res, err := r.app.DB.W.Exec(q, args...)
	must(r.t, err)
	id, _ := res.LastInsertId()
	return id
}

func TestLimitedUserSeesOnlyTheirCollectionAcrossLibraryCountsSearchAndClaude(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	hh := household(t, web)
	private := r.collection("Alex private")

	acme := r.exec(`INSERT INTO senders (name) VALUES ('Acme Energy')`)
	bank := r.exec(`INSERT INTO senders (name) VALUES ('Zed Private Bank')`)
	secret := r.exec(`INSERT INTO tags (name) VALUES ('secret-tag')`)
	shared := r.seed(alex, hh, "Gas bill", "2026-02-01", strings.Repeat("1", 64))
	hidden := r.seed(alex, private, "Mortgage statement", "2026-02-02", strings.Repeat("2", 64))
	r.exec(`UPDATE documents SET sender_id = ? WHERE id = ?`, acme, shared)
	r.exec(`UPDATE documents SET sender_id = ? WHERE id = ?`, bank, hidden)
	r.exec(`INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, hidden, secret)

	// Jo is made the way an admin would: a group over Household that cannot trash, then the person.
	var grp api.Group
	web.send("POST", "/api/groups", api.GroupRequest{Name: "Household only", Perms: []string{"view", "download", "upload", "edit"},
		CollectionIDs: []int64{hh}}).want(t, 201).into(t, &grp)
	var jo api.ManagedUser
	web.send("POST", "/api/users", api.UserRequest{Name: "Jo", Email: "jo@example.com", GroupIDs: []int64{grp.ID}}).want(t, 201).into(t, &jo)
	joWeb := r.signedIn(person{ID: jo.ID})
	cl := r.connectClaude(joWeb)

	lib := joWeb.documents(t, "")
	if lib.Total != 1 || lib.Documents[0].ID != shared {
		t.Fatalf("Jo's library = %+v", lib)
	}
	if got := joWeb.documents(t, "?q=mortgage"); got.Total != 0 {
		t.Errorf("Jo's search found %d documents of the private collection", got.Total)
	}
	if got := web.documents(t, "?q=mortgage"); got.Total != 1 {
		t.Fatalf("the owner's own search found %d, so the check above proves nothing", got.Total)
	}

	var facets api.FacetsResponse
	joWeb.get("/api/facets").want(t, 200).into(t, &facets)
	body, _ := json.Marshal(facets)
	if facets.Total != 1 || strings.Contains(string(body), "Zed Private Bank") || strings.Contains(string(body), "secret-tag") || strings.Contains(string(body), "Alex private") {
		t.Errorf("Jo's filters and counts: %s", body)
	}
	var vals api.ValuesResponse
	joWeb.get("/api/values/sender").want(t, 200).into(t, &vals)
	if body, _ := json.Marshal(vals); strings.Contains(string(body), "Zed Private Bank") {
		t.Errorf("Jo's list of senders names the private one: %s", body)
	}

	// A direct link to a private document looks exactly like a link to nothing.
	missing := joWeb.get("/api/documents/999999")
	if missing.Code != 404 {
		t.Fatalf("missing document answers %d", missing.Code)
	}
	for _, suffix := range []string{"", "/text", "/download", "/pages/1"} {
		got := joWeb.get("/api/documents/" + itoa(hidden) + suffix)
		want := joWeb.get("/api/documents/999999" + suffix)
		if got.Code != want.Code || string(got.Body) != string(want.Body) {
			t.Errorf("GET /api/documents/<private>%s answers %d %q, a missing one answers %d %q", suffix, got.Code, got.Body, want.Code, want.Body)
		}
	}

	// No delete action is offered, and asking anyway is refused.
	d := joWeb.document(t, shared)
	if slices.Contains(d.Actions, "trash") || slices.Contains(d.Actions, "delete_forever") {
		t.Errorf("Jo is offered %v", d.Actions)
	}
	joWeb.send("POST", "/api/documents/"+itoa(shared)+"/trash", nil).want(t, 403)
	joWeb.send("POST", "/api/trash/empty", nil).want(t, 403)

	// Claude acting for Jo sees the same, and no more.
	var found struct {
		Total     int               `json:"total"`
		Documents []api.DocumentRow `json:"documents"`
	}
	cl.ok("search_documents", map[string]any{"query": "mortgage"}, &found)
	if found.Total != 0 || len(found.Documents) != 0 {
		t.Errorf("Claude found %+v for Jo", found)
	}
	cl.ok("list_documents", map[string]any{}, &found)
	if found.Total != 1 || found.Documents[0].ID != shared {
		t.Errorf("Claude lists %+v for Jo", found)
	}
	var cf struct {
		Total int `json:"total"`
	}
	raw := cl.call("list_filter_values", map[string]any{})
	if strings.Contains(string(raw.Data), "Zed Private Bank") || strings.Contains(string(raw.Data), "secret-tag") {
		t.Errorf("Claude's filter values for Jo: %s", raw.Data)
	}
	_ = json.Unmarshal(raw.Data, &cf)
	if cf.Total != 1 {
		t.Errorf("Claude's count for Jo = %d", cf.Total)
	}
	var one, none struct {
		Documents []struct {
			Error string `json:"error"`
		} `json:"documents"`
	}
	cl.ok("get_documents", map[string]any{"ids": []int64{hidden}}, &one)
	cl.ok("get_documents", map[string]any{"ids": []int64{999999}}, &none)
	if len(one.Documents) != 1 || one.Documents[0].Error == "" || one.Documents[0].Error != none.Documents[0].Error {
		t.Errorf("a private document reads as %+v, a missing one as %+v", one, none)
	}
	hiddenTrash, missingTrash := cl.call("move_to_trash", map[string]any{"id": hidden}), cl.call("move_to_trash", map[string]any{"id": 999999})
	if !hiddenTrash.IsError || hiddenTrash.Text != missingTrash.Text {
		t.Errorf("Claude trashing a private document: %q, a missing one: %q", hiddenTrash.Text, missingTrash.Text)
	}
	if tr := cl.call("move_to_trash", map[string]any{"id": shared}); !tr.IsError {
		t.Error("Claude trashed a document for someone who cannot delete")
	}
	if got := web.document(t, shared); got.InTrash {
		t.Error("the document was trashed")
	}
}

// enrolPasskey registers a software passkey for the signed-in person.
func enrolPasskey(t *testing.T, c *client) *authenticator {
	t.Helper()
	au := newAuthenticator(t)
	var begin api.PasskeyBeginResponse
	c.send("POST", "/api/passkeys/begin", nil).want(t, 200).into(t, &begin)
	c.send("POST", "/api/passkeys/finish", api.PasskeyFinishRequest{Ceremony: begin.Ceremony, Name: "Laptop",
		Credential: au.register(t, challengeOf(t, begin.Options))}).want(t, 204)
	return au
}

func challengeOf(t *testing.T, options json.RawMessage) string {
	t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	must(t, json.Unmarshal(options, &o))
	if o.PublicKey.Challenge == "" {
		t.Fatalf("no challenge in %s", options)
	}
	return o.PublicKey.Challenge
}

// confirmWithPasskey does the step-up check for an action and returns the grant.
func confirmWithPasskey(t *testing.T, c *client, au *authenticator, action string) string {
	t.Helper()
	var begin api.PasskeyBeginResponse
	c.send("POST", "/api/stepup/begin", api.StepupBeginRequest{Action: action}).want(t, 200).into(t, &begin)
	var grant api.StepupResponse
	c.send("POST", "/api/stepup/finish", api.PasskeyFinishRequest{Ceremony: begin.Ceremony,
		Credential: au.assert(challengeOf(t, begin.Options), 0)}).want(t, 200).into(t, &grant)
	return grant.Token
}

func (r *rig) maintenanceAt(now time.Time) *maintenance.Service {
	a := r.app
	// The app's own start-up run clears every unfinished snapshot in the folder, this one's too.
	poll(r.t, "the app's start-up maintenance run has finished", func() bool {
		_, ran, err := a.Maintenance.Last(r.t.Context())
		must(r.t, err)
		return ran
	})
	return &maintenance.Service{DB: a.DB, Files: a.Files, Settings: a.Settings, Auth: a.Auth, Mail: a.Mail, OAuth: a.OAuth,
		Jobs: a.Queue, SecLog: seclog.New(a.DB), DataDir: r.data, Now: func() time.Time { return now }}
}

func TestWhatClaudeTrashedWaitsForAPersonWhoEmptiesItWithAPasskey(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	hh := household(t, web)
	byClaude := r.seed(alex, hh, "Old insurance letter", "2020-01-01", strings.Repeat("3", 64))
	byAlex := r.seed(alex, hh, "Old gas bill", "2020-01-02", strings.Repeat("4", 64))
	au := enrolPasskey(t, web)

	cl := r.connectClaude(web)
	cl.ok("move_to_trash", map[string]any{"id": byClaude}, nil)
	web.send("POST", "/api/documents/"+itoa(byAlex)+"/trash", nil).want(t, 204)

	// Thirty-one days on, the nightly clean-up has run: Alex's own is purged, Claude's still waits.
	res, err := r.maintenanceAt(time.Now().Add(31 * 24 * time.Hour)).RunOnce(t.Context())
	must(t, err)
	if !res.OK {
		t.Fatalf("maintenance = %+v", res)
	}
	var trash api.TrashResponse
	web.get("/api/trash").want(t, 200).into(t, &trash)
	if len(trash.Documents) != 1 || trash.Documents[0].ID != byClaude || !trash.Documents[0].ByClaude {
		t.Fatalf("trash after 31 days = %+v", trash.Documents)
	}

	// Without the passkey check nothing is deleted.
	web.send("POST", "/api/trash/empty", nil).want(t, 403)
	web.get("/api/documents/"+itoa(byClaude)).want(t, 200)

	grant := confirmWithPasskey(t, web, au, passkey.ActionEmptyTrash)
	var emptied api.EmptyTrashResponse
	web.do("POST", "/api/trash/empty", api.EmptyTrashRequest{Seen: trash.Seen}, map[string]string{stepupHeader: grant}).want(t, 200).into(t, &emptied)
	if emptied.Count != 1 {
		t.Errorf("emptied %d documents", emptied.Count)
	}
	web.get("/api/documents/"+itoa(byClaude)).want(t, 404)
	web.get("/api/trash").want(t, 200).into(t, &trash)
	if len(trash.Documents) != 0 {
		t.Errorf("trash after emptying = %+v", trash.Documents)
	}
	// The grant is spent: it cannot empty the Trash a second time.
	another := r.seed(alex, hh, "Another", "2020-01-03", strings.Repeat("5", 64))
	web.send("POST", "/api/documents/"+itoa(another)+"/trash", nil).want(t, 204)
	web.do("POST", "/api/trash/empty", nil, map[string]string{stepupHeader: grant}).want(t, 403)
}

const stepupHeader = web.StepupHeader
