//go:build dev

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestBoardMakesTheHouseholdThatSettingsIsLookedAtWith(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), "-board")
	// Gone before its folder is removed, or it writes into it meanwhile.
	defer s.stop()

	var who struct{ Sam struct{ Session string } }
	b, err := os.ReadFile(filepath.Join(s.data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &who); err != nil {
		t.Fatal(err)
	}
	asSam := func(path string, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(s.ctx, "GET", s.info.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", "__Host-archive="+who.Sam.Session)
		res, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s as Sam: %d %v %.200s", path, res.StatusCode, err, b)
		}
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	names := func(path string, as func(string, any)) (out []string) {
		var got api.CollectionsResponse
		as(path, &got)
		for _, c := range got.Collections {
			out = append(out, c.Name)
		}
		slices.Sort(out)
		return out
	}
	asAlex := func(path string, out any) { t.Helper(); s.send("GET", s.info.URL+path, "", out) }

	if got := names("/api/collections", asAlex); !slices.Equal(got, []string{"Allotment", "Car", "Household", "Medical", "Sam’s school"}) {
		t.Errorf("collections: %v", got)
	}
	if got := names("/api/collections", asSam); !slices.Equal(got, []string{"Car", "Household", "Sam’s school"}) {
		t.Errorf("Sam's collections: %v", got)
	}

	// The clinic's letter came after the bill, and Sam may not see it.
	for person, as := range map[string]func(string, any){"Alex": asAlex, "Sam": asSam} {
		var docs api.DocumentsResponse
		as("/api/documents?sort=added&limit=3", &docs)
		var titles []string
		for _, d := range docs.Documents {
			titles = append(titles, d.Title)
		}
		if clinic := slices.Contains(titles, "Your test results"); clinic != (person == "Alex") || !slices.Contains(titles, "Electricity bill Dec 2026") {
			t.Errorf("%s's newest: %v", person, titles)
		}
	}

	var rules api.RulesResponse
	asAlex("/api/rules", &rules)
	if len(rules.Rules) != 5 || !strings.HasPrefix(rules.Rules[0].Text, "British English:") {
		t.Errorf("instructions: %+v", rules.Rules)
	}

	var mail api.MailSettingsResponse
	asAlex("/api/settings/mail", &mail)
	if len(mail.Senders) != 3 || len(mail.RecentSkipped) != 2 {
		t.Errorf("%d senders, left out: %+v", len(mail.Senders), mail.RecentSkipped)
	}

	var claude api.ConnectorResponse
	asAlex("/api/connector", &claude)
	did := map[string]bool{}
	for _, a := range claude.Activity {
		did[a.For+": "+a.What] = true
	}
	if !did["Sam Okafor: Changed the collection of MOT certificate"] || !did["Alex Rivera: Changed the tags of Electricity bill Dec 2026"] || len(claude.Clients) != 2 {
		t.Errorf("Claude: %+v", claude)
	}

	var invited api.InvitesResponse
	asAlex("/api/invites", &invited)
	if len(invited.Invites) != 1 || invited.Invites[0].Name != "Casey" {
		t.Errorf("invited: %+v", invited.Invites)
	}
}
