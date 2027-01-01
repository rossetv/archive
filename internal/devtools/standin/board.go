//go:build dev

package main

// The household the -board flag makes, to look at Settings with: five
// collections, four groups, someone invited, instructions, a letter that came
// by email, and what Claude did.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/rulecheck"
)

const (
	billFile    = "acme-electricity-2026-12-11.pdf" // of householdPapers
	motFile     = "mot-certificate.pdf"
	clinicFile  = "test-results.pdf"
	claudeBack  = "https://claude.ai/api/mcp/auth_callback"
	iPhoneAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
)

// addBoardPapers makes the fake AI know how to file what only this household has.
func addBoardPapers() {
	for _, k := range householdPapers {
		if k.file == billFile {
			k.answer["note"] = "Paid by direct debit"
		}
	}
	householdPapers = append(householdPapers, boardPapers...)
}

var boardPapers = []kept{
	{motFile, 0, []string{"Stark Motors", "MOT certificate", "Vehicle AB00 ABC", "Valid until 3 May 2027"},
		filing("MOT certificate", "2026-05-04", "Stark Motors", "Certificate", nil, "", "car")},
	{clinicFile, 0, []string{"Example Clinic", "Alex Example", "Your test results", "Date: 14 December 2026"},
		filing("Your test results", "2026-12-14", "Example Clinic", "Letter", []string{"Alex"}, "", "health")},
}

var boardNames = map[string]string{"alex": "Alex Rivera", "sam": "Sam Okafor", "robin": "Robin Featherstonehaugh-Villanueva"}

// boardPeople makes the three who sign in, as the setup page and People do.
func (l *library) boardPeople(ctx context.Context) {
	tok, _, err := l.a.Auth.EnsureSetupLink(ctx)
	must(err)
	_, err = l.a.Auth.CompleteSetup(ctx, tok, "alex@example.com", boardNames["alex"])
	must(err)
	for _, who := range []string{"sam", "robin"} {
		_, err = l.a.Auth.CreateUser(ctx, who+"@example.com", boardNames[who])
		must(err)
	}
	for who, id := range l.userIDs(ctx) {
		must(l.a.Auth.SetPassword(ctx, id, l.creds.Password))
		code, err := totp.GenerateCode(l.creds.TOTP[who], time.Now())
		must(err)
		must(l.a.Auth.ConfirmTOTP(ctx, id, l.creds.TOTP[who], code, 0, ""))
		_, err = l.a.DB.W.ExecContext(ctx, `UPDATE users SET totp_last_step = 0 WHERE id = ?`, id)
		must(err)
	}
}

// boardFiles makes the collections, the groups and the details, and files the
// documents; a.Run must be running.
func (l *library) boardFiles(ctx context.Context, docs int, ids map[string]int64, opts []ai.Option) {
	alex := ids["alex"]
	var home int64 // the one a new install has
	must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM collections WHERE is_default`).Scan(&home))
	var held api.CollectionsResponse
	l.ask(ctx, alex, "PUT", "/api/collections", api.CollectionsRequest{DefaultID: home, Collections: []api.CollectionInput{
		{ID: home, Name: "Household"}, {Name: "Car"}, {Name: "Medical"}, {Name: "Sam’s school"}, {Name: "Allotment"},
	}}, &held)
	// In the order householdPapers counts in; Allotment stays empty.
	for _, name := range []string{"Household", "Car", "Medical", "Sam’s school"} {
		l.cols = append(l.cols, l.collection(ctx, name))
	}

	group := func(name string, perms authz.Perm, cols ...int64) int64 {
		id, err := l.a.Auth.CreateGroup(ctx, auth.Group{Name: name, Perms: perms, Collections: cols})
		must(err)
		return id
	}
	// Sam may change settings, and sees neither Medical nor Allotment.
	household := group("Household", authz.View|authz.Download|authz.Upload|authz.Edit|authz.Trash|authz.ManageSettings, l.cols[0], l.cols[1])
	school := group("School", authz.View|authz.Upload, l.cols[schoolSlot])
	viewers := group("Viewers", authz.View, l.cols[0])
	must(l.a.Auth.SetUserGroups(ctx, ids["sam"], []int64{household, school}))
	must(l.a.Auth.SetUserGroups(ctx, ids["robin"], []int64{viewers}))
	_, err := l.a.Auth.IssueNamedInvite(ctx, "Casey", "casey@example.com", []int64{viewers}, 7*24*time.Hour)
	must(err)

	p, err := l.a.Auth.PrincipalFor(ctx, alex)
	must(err)
	attrs := &attrchange.Service{DB: l.a.DB}
	team, err := attrs.Add(ctx, p, attrchange.New{Name: "Team", Kind: attributes.One, Rule: "The team or club a document is about"})
	must(err)
	l.leaveUnsure(ctx, team.Key)
	_, err = rulecheck.CheckAttribute(ctx, l.a.DB, ai.New(ai.OpenAI, l.creds.AIKey, opts...), "gpt-5-mini",
		rulecheck.Draft{Name: team.Name, Kind: team.Kind, Rule: team.Rule})
	must(err)
	everywhere, in := false, []int64{l.cols[schoolSlot]}
	_, err = attrs.Edit(ctx, p, team.Key, attrchange.Patch{Everywhere: &everywhere, Collections: &in})
	must(err)
	// Amount and Due too, or the letter could not show what is to be paid and when.
	l.turn(ctx, attrs, p, true, []string{"account", "amount", "due"})

	l.fill(ctx, docs, alex)
	add := l.adder(ctx, alex)
	file := func(want func(kept) bool) {
		for _, k := range householdPapers {
			if want(k) {
				add(pagesPDF([][]string{k.lines}, nil, ""), k.file, l.cols[k.col])
			}
		}
		l.wait(ctx, 2*time.Minute)
	}
	// The welcome letter and the two after it would wait with a question, or
	// merge senders; the newest bill and the clinic's letter come by email.
	not := []string{welcomeFile, "acme-holdings.pdf", "stark-service-plan.pdf", billFile, clinicFile, dashFile}
	file(func(k kept) bool { return !slices.Contains(not, k.file) })
	// After the other bills, as in household.
	file(func(k kept) bool { return k.file == dashFile })
}

func (l *library) collection(ctx context.Context, name string) (id int64) {
	must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM collections WHERE name = ?`, name).Scan(&id))
	return id
}

// boardLife adds what happened since: instructions, post, what Claude did and,
// last so that the log ends with it, two more senders.
func (l *library) boardLife(ctx context.Context, ms *mailServer, ctl *control, ids map[string]int64, opts []ai.Option) {
	alex := ids["alex"]
	l.boardRules(ctx, alex, opts)

	send := func(subject string, files []attachment) {
		ctl.last = files
		msg, _, err := ctl.message(ctx, mailRequest{Again: true, Subject: subject})
		must(err)
		ms.append(inbox, msg)
		l.creds.Arrived = append(l.creds.Arrived, msg)
		must(l.a.Mail.Poll(ctx))
	}
	send("Holiday clip", []attachment{{"video/mp4", "holiday-clip.mp4", []byte("not a film")}})
	send("Newsletter", []attachment{})
	emailed := func(file string) (doc int64) {
		var before int64
		must(l.a.DB.R.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM documents`).Scan(&before))
		k := householdPapers[slices.IndexFunc(householdPapers, func(k kept) bool { return k.file == file })]
		send(k.answer["title"].(string), []attachment{{"application/pdf", file, pagesPDF([][]string{k.lines}, nil, "")}})
		for deadline := time.Now().Add(time.Minute); doc == 0; time.Sleep(100 * time.Millisecond) {
			must(l.a.DB.R.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM documents WHERE id > ? AND source = 'email'`, before).Scan(&doc))
			if doc == 0 && time.Now().After(deadline) {
				must(fmt.Errorf("the emailed %s never arrived", file))
			}
		}
		l.wait(ctx, time.Minute)
		return doc
	}
	emailed(billFile)
	clinic := emailed(clinicFile)
	var moved api.DocumentResponse
	medical := l.cols[2]
	l.ask(ctx, alex, "PATCH", fmt.Sprintf("/api/documents/%d", clinic), api.PatchRequest{Collection: &medical}, &moved)

	var mot int64
	must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM documents WHERE filename = ?`, motFile).Scan(&mot))
	var trip []int64
	rows, err := l.a.DB.R.QueryContext(ctx, `SELECT id FROM documents WHERE collection_id = ? AND status = 'ready' AND trashed_at IS NULL AND id <> ? ORDER BY id DESC LIMIT 3`, l.cols[0], mot)
	must(err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		must(rows.Scan(&id))
		trip = append(trip, id)
	}
	must(rows.Err())
	claude := l.connectClaude(ctx)
	claude(ctx, alex)("bulk_edit", map[string]any{"ids": trip, "op": "add_tag", "value": map[string]any{"name": "travel"}})
	claude(ctx, ids["sam"])("edit_document", map[string]any{"id": mot, "collection_id": l.cols[1]})

	var saved map[string]any
	l.ask(ctx, alex, "PUT", "/api/settings/mail", map[string]any{"server": "127.0.0.1", "port": ms.port, "login": mailLogin, "password": l.creds.Mail,
		"accept_for": mailTo, "read_folder": inbox, "processed_folder": processedFolder, "require_authenticated_sender": true,
		"trusted_authserv_id": "mx.example.com", "senders": []map[string]any{
			{"address": "alex@example.net", "user_id": alex}, {"address": "alex.work@example.org", "user_id": alex},
			{"address": "sam@example.com", "user_id": ids["sam"]}}}, &saved)

	// Making all this signed each of them in over and over.
	for _, id := range ids {
		must(l.a.Auth.RevokeAllSessions(ctx, id))
	}
	_, err = l.a.Auth.CreateSession(ctx, alex, auth.KindNormal, "203.0.113.24", iPhoneAgent, true)
	must(err)
}

func (l *library) boardRules(ctx context.Context, alex int64, opts []ai.Option) {
	texts := []string{
		"British English: Write titles and notes in British English, whatever the document is written in.",
		"Document date: Use the date the document is about, not the date it was scanned or sent.",
		"Money: When a title or note mentions an amount, keep the currency symbol the document uses.",
		"Titles: Give each document a short plain title a person would search for: what it is, and when.",
		"Needs a look: If the text is mostly unreadable or cut off, ask me instead of guessing.",
	}
	var rules []api.FilingRule
	for _, text := range texts {
		rules = append(rules, api.FilingRule{Text: text})
	}
	var held api.RulesResponse
	l.ask(ctx, alex, "GET", "/api/rules", nil, &held)
	l.ask(ctx, alex, "PUT", "/api/rules", api.RulesRequest{Rules: rules, Version: held.Version}, &held)

	const car, health = "Anything about the car, its insurance or its repairs", "Results, prescriptions and hospital letters"
	var cols api.CollectionRulesResponse
	l.ask(ctx, alex, "GET", "/api/collection-rules", nil, &cols)
	l.ask(ctx, alex, "PUT", "/api/collection-rules", api.CollectionRulesRequest{Version: cols.Version, Rules: []api.CollectionRuleInput{
		{Kind: collections.AI, Value: car, CollectionID: l.cols[1]},
		{Kind: collections.Sender, Value: "*@school.example.com", CollectionID: l.cols[schoolSlot]},
		{Kind: collections.AI, Value: health, CollectionID: l.cols[2]},
	}}, &cols)

	checker := ai.New(ai.OpenAI, l.creds.AIKey, opts...)
	check := func(list rulecheck.List, texts []string) {
		for i := range texts {
			_, err := rulecheck.Check(ctx, l.a.DB, checker, "gpt-5-mini", list, texts, i)
			must(err)
		}
	}
	check(rulecheck.Filing, texts)
	check(rulecheck.Collection, []string{car, health})
}

var hiddenInput = regexp.MustCompile(`<input type="hidden" name="(\w+)" value="([^"]*)">`)

// connectClaude registers Claude once, as claude.ai does, and returns what
// connects a person to it and uses its tools as them.
func (l *library) connectClaude(ctx context.Context) func(context.Context, int64) func(string, any) {
	do := func(method, path, body string, head map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, method, l.public+path, strings.NewReader(body))
		for k, v := range head {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		l.a.Handler.ServeHTTP(rec, req)
		if rec.Code >= 400 {
			must(fmt.Errorf("%s %s: %d %.200s", method, path, rec.Code, rec.Body))
		}
		return rec
	}
	read := func(rec *httptest.ResponseRecorder, out any) { must(json.Unmarshal(rec.Body.Bytes(), out)) }
	var client struct {
		ID string `json:"client_id"`
	}
	read(do("POST", "/oauth/register", `{"client_name":"Claude","redirect_uris":["`+claudeBack+`"]}`,
		map[string]string{"Content-Type": "application/json"}), &client)

	return func(ctx context.Context, user int64) func(string, any) {
		session, err := l.a.Auth.CreateSession(ctx, user, auth.KindNormal, "127.0.0.1", "standin", true)
		must(err)
		browser := map[string]string{"Cookie": "__Host-archive=" + session, "Content-Type": "application/x-www-form-urlencoded",
			"Origin": l.public, "Sec-Fetch-Site": "same-origin"}
		verifier := l.creds.Password + l.creds.Password // long enough, and nobody's secret
		challenge := sha256.Sum256([]byte(verifier))
		consent := do("GET", "/oauth/authorize?"+url.Values{"client_id": {client.ID}, "redirect_uri": {claudeBack}, "response_type": {"code"},
			"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}}.Encode(), "", browser)
		form := url.Values{"decision": {"allow"}}
		for _, m := range hiddenInput.FindAllSubmatch(consent.Body.Bytes(), -1) {
			form.Set(string(m[1]), string(m[2]))
		}
		to, err := url.Parse(do("POST", "/oauth/authorize", form.Encode(), browser).Header().Get("Location"))
		must(err)
		var token struct {
			Access string `json:"access_token"`
		}
		read(do("POST", "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client.ID}, "redirect_uri": {claudeBack},
			"code": {to.Query().Get("code")}, "code_verifier": {verifier}}.Encode(),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}), &token)

		return func(tool string, args any) {
			var body bytes.Buffer
			must(json.NewEncoder(&body).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": tool, "arguments": args}}))
			res := do("POST", "/mcp", body.String(), map[string]string{"Authorization": "Bearer " + token.Access,
				"Content-Type": "application/json", "Accept": "application/json, text/event-stream"})
			var out struct {
				Result *struct {
					IsError bool `json:"isError"`
				} `json:"result"`
			}
			read(res, &out)
			if out.Result == nil || out.Result.IsError || res.Code != http.StatusOK {
				must(fmt.Errorf("Claude's %s: %d %.300s", tool, res.Code, res.Body))
			}
		}
	}
}
