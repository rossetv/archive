package test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/db/dbtest"
	"github.com/rossetv/archive/internal/settings"
)

var five = []string{"sender", "type", "person", "tag", "note"}

// answering is the fake AI's filing for the form with every ready-made
// attribute: each property is there, empty unless set names it.
func answering(set map[string]any) func(string) map[string]any {
	return func(string) map[string]any {
		f := defaultFiling()
		f["account"] = map[string]any{"id": "", "others": []string{}}
		f["amount"] = map[string]any{"figure": "", "currency": ""}
		f["due"], f["expires"], f["about"], f["number"] = "", "", "", ""
		maps.Copy(f, set)
		return f
	}
}

func accountID(id string) map[string]any { return map[string]any{"id": id, "others": []string{}} }

// file uploads a letter printing text, answered by the AI as set says, and
// returns it once it is filed.
func (c *client) file(t *testing.T, text string, set map[string]any) api.DocumentResponse {
	t.Helper()
	c.r.ai.set(func() { c.r.ai.filing = answering(set) })
	// Enough words for the text layer to be taken rather than read as a picture.
	ids := c.upload(t, map[string][]byte{"letter.pdf": pdfOf(text + " for your records and our files, with thanks")})
	d := c.settled(t, ids[0])
	if d.Status != "ready" {
		t.Fatalf("%q: status %q, reason %q", text, d.Status, d.Reason)
	}
	return d
}

func (c *client) setUp(t *testing.T, on ...string) {
	t.Helper()
	c.send("PUT", "/api/attributes/setup", api.AttributeSetupRequest{On: on}).want(t, 204)
}

func (c *client) attributes(t *testing.T) api.AttributesResponse {
	t.Helper()
	var out api.AttributesResponse
	c.get("/api/attributes").want(t, 200).into(t, &out)
	return out
}

// switchedOn is the keys of those Settings lists as on.
func switchedOn(a api.AttributesResponse) []string {
	var keys []string
	for _, x := range a.Attributes {
		if x.On {
			keys = append(keys, x.Key)
		}
	}
	slices.Sort(keys)
	return keys
}

func (c *client) addAttribute(t *testing.T, name, kind string) string {
	t.Helper()
	var out api.SettingsAttribute
	c.send("POST", "/api/attributes", api.NewAttributeRequest{Name: name, Kind: kind, Rule: "The " + name + " it concerns."}).want(t, 200).into(t, &out)
	return out.Key
}

func value(d api.DocumentResponse, key string) api.AttributeValue {
	for _, v := range d.Attributes {
		if v.Key == key {
			return v
		}
	}
	return api.AttributeValue{}
}

// name is what the document has for a list attribute of one name, "" for none.
func name(d api.DocumentResponse, key string) string {
	if refs := value(d, key).Refs; len(refs) == 1 {
		return refs[0].Name
	}
	return ""
}

func account(d api.DocumentResponse) api.AccountValue {
	if a := value(d, "account").Account; a != nil {
		return *a
	}
	return api.AccountValue{}
}

// changes reads Activity's list of changes, newest first.
func (c *client) changes(t *testing.T) []api.ChangeLine {
	t.Helper()
	var a api.ActivityResponse
	c.get("/api/activity?show=changes&count=1000").want(t, 200).into(t, &a)
	var rows []api.ChangeLine
	for _, x := range a.Lately.Entries {
		rows = append(rows, *x.Line)
	}
	return rows
}

// offered is the Undo of each change Activity shows, by its id: on its line
// where the line holds it alone, and else among what See changes shows.
func (c *client) offered(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, l := range c.changes(t) {
		if l.Changes == 1 {
			out[l.ID] = l.Undo
			continue
		}
		var detail struct {
			Changes []struct{ ID, Undo string }
		}
		c.get("/api/changes/"+l.ID+"/"+l.First).want(t, 200).into(t, &detail)
		for _, thing := range detail.Changes {
			out[thing.ID] = thing.Undo
		}
	}
	return out
}

// undoNewest takes back the newest change Activity lists, as its own Undo does.
func (c *client) undoNewest(t *testing.T) {
	t.Helper()
	rows := c.changes(t)
	if len(rows) == 0 || c.offered(t)[rows[0].ID] == "" {
		t.Fatalf("Activity offers no undo: %+v", rows)
	}
	c.send("POST", c.offered(t)[rows[0].ID], nil).want(t, 200)
}

func newAlex(t *testing.T) (*rig, *client) {
	t.Helper()
	r := newRig(t)
	return r, r.signedIn(r.person("Alex", "alex@example.com", admin, true))
}

func TestAttributesSetupTurnsOnWhatAFreshInstallTicks(t *testing.T) {
	t.Parallel()
	_, web := newAlex(t)
	got := web.attributes(t)
	if want := slices.Sorted(slices.Values(five)); !slices.Equal(switchedOn(got), want) || len(got.Attributes) != 12 {
		t.Fatalf("a fresh install lists %d, on %v", len(got.Attributes), switchedOn(got))
	}
	ticked := append(slices.Clone(five), "account", "amount", "due")
	web.setUp(t, ticked...)
	got = web.attributes(t)
	if want := slices.Sorted(slices.Values(ticked)); got.On != 8 || !slices.Equal(switchedOn(got), want) {
		t.Errorf("on %d: %v", got.On, switchedOn(got))
	}
}

func TestAttributesOfABillAreFiledAndTheNextBillJoinsItsAccount(t *testing.T) {
	t.Parallel()
	_, web := newAlex(t)
	web.setUp(t, append(slices.Clone(five), "account", "amount", "due")...)

	first := web.file(t, "Acme Energy account 1234 5678 total 132.08 due 4 January 2027", map[string]any{
		"account": accountID("1234 5678"), "amount": map[string]any{"figure": "132.08", "currency": "GBP"}, "due": "2027-01-04"})
	if a := account(first); a.Of != "Acme Energy" || a.ID != "1234 5678" {
		t.Errorf("account = %+v", a)
	}
	if v := value(first, "amount").Amount; v == nil || *v != (api.AmountValue{Figure: "132.08", Currency: "GBP"}) {
		t.Errorf("amount = %+v", v)
	}
	if d := value(first, "due").Date; d != "2027-01-04" {
		t.Errorf("due = %q", d)
	}
	var later api.SettingsAttribute
	on := true
	web.send("PATCH", "/api/attributes/expires", api.AttributePatchRequest{On: &on}).want(t, 200).into(t, &later)
	if !later.On {
		t.Error("expires did not turn on")
	}

	second := web.file(t, "Acme Energy account 1234-5678 quarterly statement", map[string]any{"account": accountID("1234-5678")})
	if a := account(second); a.ValueID != account(first).ValueID {
		t.Fatalf("the second bill has account %+v, the first %+v", a, account(first))
	}
	if d := web.document(t, first.ID); d.SeeAll["account"] != 2 {
		t.Errorf("see all = %v", d.SeeAll)
	}
	both := web.documents(t, "?account="+itoa(account(first).ValueID))
	if both.Total != 2 {
		t.Errorf("the account lists %d documents", both.Total)
	}
}

func TestAttributeAccountIDsReachTheAIOnlyWhenTheDocumentPrintsThem(t *testing.T) {
	t.Parallel()
	r, web := newAlex(t)
	web.setUp(t, append(slices.Clone(five), "account")...)
	web.file(t, "Acme Energy account 1234 5678 statement", map[string]any{"account": accountID("1234 5678")})

	sent := func(text string) string {
		web.file(t, text, nil)
		r.ai.mu.Lock()
		defer r.ai.mu.Unlock()
		return r.ai.inputs[len(r.ai.inputs)-1]
	}
	if got := sent("Acme Energy reminder for account 1234-5678"); !strings.Contains(got, `known_ids\":`) {
		t.Fatal("a printed ID was not offered, so this shows nothing")
	}
	got := sent("Example Clinic appointment letter, nothing to pay")
	for _, id := range []string{`known_ids\":`, "1234 5678", "1234-5678", "12345678"} {
		if strings.Contains(got, id) {
			t.Errorf("the request for a letter that prints no ID holds %q", id)
		}
	}
}

func TestAttributeSenderDeletedAndUndoneBringsBackSendersAndAccountNames(t *testing.T) {
	t.Parallel()
	_, web := newAlex(t)
	web.setUp(t, append(slices.Clone(five), "account")...)
	energy := web.file(t, "Acme Energy account 1234 5678 statement", map[string]any{"account": accountID("1234 5678")})
	bank := web.file(t, "Umbrella Bank account 9876 5432 statement", map[string]any{"sender": "Umbrella Bank", "account": accountID("9876 5432")})
	water := web.file(t, "Globex Water quarterly letter", map[string]any{"sender": "Globex Water"})
	web.send("POST", "/api/documents/"+itoa(water.ID)+"/trash", nil).want(t, 204)

	var refusal api.UndoRefusal
	web.send("DELETE", "/api/attributes/sender", nil).want(t, 409).into(t, &refusal)
	if i := refusal.Impact; i.Documents != 2 || i.InTrash != 1 || i.Values != 3 || !i.NamesAccounts {
		t.Fatalf("warning = %+v", i)
	}
	if d := web.document(t, energy.ID); d.Sender == nil {
		t.Fatal("the warning alone took the sender")
	}
	web.send("DELETE", "/api/attributes/sender?confirm=1", nil).want(t, 204)
	if d := web.document(t, energy.ID); d.Sender != nil || account(d).Of != "" || account(d).ID != "1234 5678" {
		t.Fatalf("after the delete: sender %v, account %+v", d.Sender, account(d))
	}

	web.undoNewest(t)
	for id, want := range map[int64]string{energy.ID: "Acme Energy", bank.ID: "Umbrella Bank", water.ID: "Globex Water"} {
		if d := web.document(t, id); d.Sender == nil || d.Sender.Name != want {
			t.Errorf("document %d sender = %v, want %q", id, d.Sender, want)
		}
	}
	for _, d := range []api.DocumentResponse{energy, bank} {
		if got := account(web.document(t, d.ID)).Of; got != d.Sender.Name {
			t.Errorf("account of document %d is named %q, want %q", d.ID, got, d.Sender.Name)
		}
	}
}

func TestAttributesMergedKeepTheTargetsValueAndActivityUndoesIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	col := household(t, web)
	club, team := web.addAttribute(t, "Club", "one"), web.addAttribute(t, "Team", "one")
	var docs []int64
	for i := range 9 {
		id := r.seed(alex, col, "School letter "+itoa(int64(i)), "2026-01-01", strings.Repeat(itoa(int64(i)), 64))
		set := map[string]api.AttributeChange{club: {Ref: &api.SetRef{Name: "Chess club"}}}
		if i < 4 {
			set[team] = api.AttributeChange{Ref: &api.SetRef{Name: "Under-12s"}}
		}
		patch(t, web, id, api.PatchRequest{Attributes: set})
		docs = append(docs, id)
	}

	var impact api.AttributeMergeImpact
	web.get("/api/attributes/"+club+"/merge-impact?into="+team).want(t, 200).into(t, &impact)
	if impact.Documents != 9 || impact.Both != 4 {
		t.Fatalf("warning = %+v", impact)
	}
	web.send("POST", "/api/attributes/"+club+"/merge", api.AttributeMergeRequest{Into: team}).want(t, 200)
	for i, id := range docs {
		want := "Chess club"
		if i < 4 {
			want = "Under-12s"
		}
		if d := web.document(t, id); name(d, team) != want || name(d, club) != "" {
			t.Errorf("merged, document %d has team %q and club %q", i, name(d, team), name(d, club))
		}
	}
	if slices.Contains(switchedOn(web.attributes(t)), club) {
		t.Error("Club is still there")
	}

	web.undoNewest(t)
	for i, id := range docs {
		want := ""
		if i < 4 {
			want = "Under-12s"
		}
		if d := web.document(t, id); name(d, team) != want || name(d, club) != "Chess club" {
			t.Errorf("undone, document %d has team %q and club %q", i, name(d, team), name(d, club))
		}
	}
}

func TestAttributeSenderMergeIsRememberedByTheNextFiling(t *testing.T) {
	t.Parallel()
	_, web := newAlex(t)
	long := web.file(t, "Acme Energy Holdings Ltd letter", map[string]any{"sender": "Acme Energy Holdings Ltd"})
	short := web.file(t, "Acme Energy letter", nil)
	web.send("POST", "/api/taxonomy/sender/"+itoa(long.Sender.ID)+"/merge", api.MergeRequest{IntoID: short.Sender.ID}).want(t, 200)

	next := web.file(t, "Acme Energy Holdings Ltd bill", map[string]any{"sender": "Acme Energy Holdings Ltd"})
	if next.Sender == nil || next.Sender.ID != short.Sender.ID {
		t.Errorf("the next bill has sender %v, want %v", next.Sender, short.Sender)
	}
}

func TestAttributeCannotBeTurnedOnBeyondTwelve(t *testing.T) {
	t.Parallel()
	_, web := newAlex(t)
	ready := []string{"account", "amount", "due", "expires", "about", "number"}
	web.setUp(t, append(slices.Clone(five[:4]), ready...)...)
	web.addAttribute(t, "Club", "one")
	team := web.addAttribute(t, "Team", "one")
	on, off := true, false
	if got := web.attributes(t); got.On != 12 || got.Most != 12 {
		t.Fatalf("on %d of %d", got.On, got.Most)
	}
	web.send("PATCH", "/api/attributes/note", api.AttributePatchRequest{On: &on}).want(t, 400)
	if got := web.attributes(t); got.On != 12 || slices.Contains(switchedOn(got), "note") {
		t.Fatalf("a thirteenth went on: %v", switchedOn(got))
	}
	web.send("PATCH", "/api/attributes/"+team, api.AttributePatchRequest{On: &off}).want(t, 200)
	web.send("PATCH", "/api/attributes/note", api.AttributePatchRequest{On: &on}).want(t, 200)
}

// jsonName is what a history entry records of one value, followed to what it is
// called now.
type jsonName struct {
	Name string    `json:"name"`
	Now  *jsonName `json:"now"`
}

func recorded(t *testing.T, old string) []string {
	t.Helper()
	var list []jsonName
	switch {
	case old == "" || old == "null":
	case strings.HasPrefix(old, "["):
		must(t, json.Unmarshal([]byte(old), &list))
	default:
		var one jsonName
		must(t, json.Unmarshal([]byte(old), &one))
		list = append(list, one)
	}
	out := []string{}
	for _, n := range list {
		for n.Now != nil {
			n = *n.Now
		}
		out = append(out, n.Name)
	}
	slices.Sort(out)
	return out
}

// carries is what a document answers with for the history field.
func carries(d api.DocumentResponse, field string) []string {
	out := []string{}
	refs := map[string][]api.Ref{"tags": d.Tags, "person": d.People}[field]
	switch {
	case field == "sender" && d.Sender != nil:
		refs = []api.Ref{*d.Sender}
	case field == "type" && d.Type != nil:
		refs = []api.Ref{*d.Type}
	}
	for _, r := range refs {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return out
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	var out string
	if s != "" {
		must(t, json.Unmarshal([]byte(s), &out))
	}
	return out
}

func query(t *testing.T, q *sql.DB, stmt string, args ...any) [][]string {
	t.Helper()
	rows, err := q.Query(stmt, args...)
	must(t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	must(t, err)
	var out [][]string
	for rows.Next() {
		row, into := make([]string, len(cols)), make([]any, len(cols))
		for i := range into {
			into[i] = &row[i]
		}
		must(t, rows.Scan(into...))
		out = append(out, row)
	}
	must(t, rows.Err())
	return out
}

func column(rows [][]string) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r[0])
	}
	return out
}

// snapshot is what a document had before the upgrade.
type snapshot struct {
	title, date, status, question string
	sender, kind, note            string
	trashed                       bool
	people, tags                  []string
	history                       []string
}

func entry(id, field, who string, byClaude, undone bool) string {
	return fmt.Sprintf("%s %s by %s claude=%t undone=%t", id, field, who, byClaude, undone)
}

func TestAttributesUpgradeKeepsEveryDocumentAndEveryUndo(t *testing.T) {
	t.Parallel()
	path := dbtest.BeforeAttributes(t)
	old, err := sql.Open("sqlite", path)
	must(t, err)
	// Maintenance, at start-up after a day or in the night, purges what was trashed over a month ago.
	_, err = old.Exec(`UPDATE settings SET value = json_set(value, '$.at', strftime('%Y-%m-%dT%H:%M:%SZ', 'now')) WHERE key = 'maintenance_last';
		UPDATE documents SET trashed_at = unixepoch() WHERE trashed_at IS NOT NULL;
		-- A trashing older than trashed_at cannot be undone, so its entry moves too, and after.
		UPDATE history SET at = unixepoch() WHERE field = 'trash'`)
	must(t, err)

	was := map[int64]snapshot{}
	for _, d := range query(t, old, `SELECT d.id, COALESCE(s.name, ''), COALESCE(k.name, ''), COALESCE(d.note, ''), d.title, COALESCE(d.doc_date, ''),
		d.trashed_at IS NOT NULL, IIF(d.status = 'needs_look', 'needs', d.status), IIF(d.status = 'needs_look', d.reason, '') FROM documents d
		LEFT JOIN senders s ON s.id = d.sender_id LEFT JOIN types k ON k.id = d.type_id`) {
		id, err := strconv.ParseInt(d[0], 10, 64)
		must(t, err)
		s := snapshot{sender: d[1], kind: d[2], note: d[3], title: d[4], date: d[5], trashed: d[6] == "1", status: d[7], question: d[8],
			people: column(query(t, old, `SELECT v.name FROM document_people j JOIN people v ON v.id = j.person_id WHERE j.document_id = ? ORDER BY 1`, id)),
			tags:   column(query(t, old, `SELECT v.name FROM document_tags j JOIN tags v ON v.id = j.tag_id WHERE j.document_id = ? ORDER BY 1`, id))}
		for _, h := range query(t, old, `SELECT h.id, CASE WHEN h.field IN ('created', 'reread', 'reclassify') THEN '' ELSE h.field END,
			COALESCE(u.name, CASE WHEN h.via_claude THEN '' ELSE 'Archive' END), h.via_claude, h.undone_at IS NOT NULL
			FROM history h LEFT JOIN users u ON u.id = h.user_id WHERE h.document_id = ? AND h.field <> 'settled'`, id) {
			s.history = append(s.history, entry(h[0], h[1], h[2], h[3] == "1", h[4] == "1"))
		}
		slices.Sort(s.history)
		was[id] = s
	}
	lists := map[string][]string{}
	for kind, table := range map[string]string{"sender": "senders", "type": "types", "tag": "tags", "person": "people"} {
		lists[kind] = column(query(t, old, "SELECT name FROM "+table+" ORDER BY 1"))
	}
	changes := query(t, old, `SELECT batch, kind, old_name, action FROM value_changes WHERE action <> 'undo' AND undone_at IS NULL ORDER BY id DESC`)
	// The documents each change took its value from, but for those a person has set since.
	touched := map[string][][]string{}
	for _, c := range changes {
		batch := c[0]
		touched[batch] = query(t, old, `SELECT document_id, field FROM history h WHERE batch = ? AND undone_at IS NULL AND NOT EXISTS
			(SELECT 1 FROM history l WHERE l.document_id = h.document_id AND l.field = h.field
			AND l.id > h.id AND l.undone_at IS NULL AND l.batch IS NULL)`, batch)
		if c[3] != "rename" && len(touched[batch]) == 0 {
			t.Fatalf("the %s of the %s %q has no document to check", c[3], c[1], c[2])
		}
	}
	history := query(t, old, `SELECT id, document_id, field FROM history WHERE undone_at IS NULL ORDER BY id DESC`)
	must(t, old.Close())
	if len(was) != 58 || len(changes) != 23 {
		t.Fatalf("the old library has %d documents and %d changes to undo", len(was), len(changes))
	}

	r := newRig(t, rigOpts{data: filepath.Dir(path), bare: true})
	must(t, r.app.Settings.Put(t.Context(), settings.KeyPublicURL, publicURL))
	web := r.signedIn(person{ID: 1})

	got := web.attributes(t)
	if want := slices.Sorted(slices.Values(five)); !slices.Equal(switchedOn(got), want) || len(got.Attributes) != 12 {
		t.Errorf("after the upgrade %d are listed, on %v", len(got.Attributes), switchedOn(got))
	}
	listed := func(kind string) []string {
		var out api.TaxonomyResponse
		web.get("/api/taxonomy/"+kind).want(t, 200).into(t, &out)
		names := []string{}
		for _, v := range out.Values {
			names = append(names, v.Name)
		}
		slices.Sort(names)
		return names
	}
	for kind, names := range lists {
		slices.Sort(names)
		if now := listed(kind); !slices.Equal(now, names) {
			t.Errorf("%s list = %q, was %q", kind, now, names)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(was)) {
		d, s := web.document(t, id), was[id]
		now := snapshot{sender: strings.Join(carries(d, "sender"), ""), kind: strings.Join(carries(d, "type"), ""), note: d.Note,
			title: d.Title, date: d.Date, trashed: d.InTrash, status: d.Status, question: d.Reason,
			people: carries(d, "person"), tags: carries(d, "tags")}
		for _, h := range d.History {
			now.history = append(now.history, entry(itoa(h.ID), h.Field, h.Who, h.ByClaude, h.Undone))
		}
		slices.Sort(now.history)
		if !reflect.DeepEqual(now, s) {
			t.Errorf("document %d answers with %+v, had %+v", id, now, s)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	for _, c := range changes {
		batch, kind, oldName := c[0], c[1], c[2]
		undo := web.offered(t)[batch]
		if undo == "" {
			t.Fatalf("Activity offers no undo of the %s %q", kind, oldName)
		}
		web.send("POST", undo, nil).want(t, 200)
		if !slices.Contains(listed(kind), oldName) {
			t.Errorf("undone, the %s %q is not back", kind, oldName)
		}
		for _, h := range touched[batch] {
			doc, err := strconv.ParseInt(h[0], 10, 64)
			must(t, err)
			if now := carries(web.document(t, doc), h[1]); !slices.Contains(now, oldName) {
				t.Errorf("undone, %s of document %d = %q, without the %s %q", h[1], doc, now, kind, oldName)
			}
		}
	}

	undone := 0
	for _, h := range history {
		id, field := h[0], h[2]
		doc, err := strconv.ParseInt(h[1], 10, 64)
		must(t, err)
		offered := web.document(t, doc).History
		i := slices.IndexFunc(offered, func(e api.HistoryEntry) bool { return itoa(e.ID) == id })
		// The document does not list its bookkeeping, and an entry may have gone back with a later one.
		if i < 0 || offered[i].Undone {
			continue
		}
		if !offered[i].CanUndo {
			t.Errorf("entry %s, %s of document %d, is not offered for undo", id, field, doc)
			continue
		}
		// What it records by now: undoing a change to a list rewrote the names.
		now := query(t, r.app.DB.R, `SELECT COALESCE(old, ''), COALESCE(new, '') FROM history WHERE id = ?`, id)[0]
		before, after := now[0], now[1]
		res := web.send("POST", "/api/history/"+id+"/undo", nil)
		if res.Code != 200 {
			t.Fatalf("undo of entry %s, %s of document %d: %d %s", id, field, doc, res.Code, res.Body)
		}
		undone++
		d := web.document(t, doc)
		switch field {
		case "title", "date", "note":
			if now := map[string]string{"title": d.Title, "date": d.Date, "note": d.Note}[field]; now != jsonString(t, before) {
				t.Errorf("entry %s: %s of document %d = %q, want %s", id, field, doc, now, before)
			}
		case "trash":
			if d.InTrash {
				t.Errorf("entry %s: document %d is still in the Trash", id, doc)
			}
		case "sender", "type", "tags", "person":
			// What the change took off is back and what it put on is gone; a list
			// may carry names that other changes gave it.
			now, took, put := carries(d, field), recorded(t, before), recorded(t, after)
			for _, n := range took {
				if !slices.Contains(put, n) && !slices.Contains(now, n) {
					t.Errorf("entry %s: %s of document %d = %q, without %q", id, field, doc, now, n)
				}
			}
			for _, n := range put {
				if !slices.Contains(took, n) && slices.Contains(now, n) {
					t.Errorf("entry %s: %s of document %d = %q, still with %q", id, field, doc, now, n)
				}
			}
		}
	}
	if undone < 150 {
		t.Errorf("%d undone", undone)
	}
}
