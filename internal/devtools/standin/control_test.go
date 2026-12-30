//go:build dev

package main

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/devtools/ruleai"
)

func TestMailFromANameAndAddressSaysTheAddressDomain(t *testing.T) {
	raw, _, err := (&control{}).message(t.Context(), mailRequest{From: "Alex Doe <alex@example.net>"})
	if err != nil {
		t.Fatal(err)
	}
	if head, _, _ := strings.Cut(string(raw), "\r\n"); !strings.HasSuffix(head, "header.from=example.net") {
		t.Errorf("first line = %q", head)
	}
}

func TestAnOfferChosenForTheFakeAIStaysWhenTheModeChanges(t *testing.T) {
	t.Cleanup(func() { fake.set("ok", 0); fake.setOffer(ruleai.Change) })
	url := (&control{}).serve(0) + "/ai"
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	for _, c := range []struct {
		body   string
		status int
		offer  ruleai.Offer
	}{
		{`{"offer":"ask"}`, 200, ruleai.Ask},
		{`{"mode":"ok"}`, 200, ruleai.Ask},
		{`{"mode":"nonsense","offer":"merge"}`, 400, ruleai.Ask},
		{`{"offer":"nonsense"}`, 400, ruleai.Ask},
	} {
		// A transport of its own: the default one reads the proxy variables
		// once, before a later test has set them.
		res, err := client.Post(url, "application/json", strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != c.status || fake.offered() != c.offer {
			t.Errorf("%s: %d, offer %q", c.body, res.StatusCode, fake.offered())
		}
	}
}

func TestEmbeddingsCanBeDownOrHangAndWhatWasSentAloneIsListed(t *testing.T) {
	t.Cleanup(func() { fake.set("ok", 0); embeds.set("ok"); embeds.clear() })
	embeds.clear()
	control := (&control{}).serve(0)
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	do := func(ctx context.Context, method, url, body string) (int, string, error) {
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		return res.StatusCode, strings.TrimSpace(string(b)), err
	}
	set := func(body string) {
		if code, b, err := do(t.Context(), "POST", control+"/ai", body); code != 200 {
			t.Fatalf("%s: %d %s %v", body, code, b, err)
		}
	}
	embed := func(ctx context.Context, inputs string) (int, error) {
		code, _, err := do(ctx, "POST", srv.URL+"/v1/embeddings", `{"input":`+inputs+`}`)
		return code, err
	}
	sent := func(want string) {
		if _, got, err := do(t.Context(), "GET", control+"/embeds", ""); got != want {
			t.Errorf("/embeds = %s %v, want %s", got, err, want)
		}
	}
	sent(`[]`)

	fake.set("slow", time.Hour) // a mode of its own stays as it is
	set(`{"embed":"down"}`)
	for _, inputs := range []string{`["salary"]`, `["one","two"]`} {
		if code, err := embed(t.Context(), inputs); code != 500 {
			t.Errorf("down, %s: %d %v", inputs, code, err)
		}
	}
	if mode, _, _ := fake.get(); mode != "slow" {
		t.Errorf("mode = %q", mode)
	}
	fake.set("ok", 0)

	set(`{"embed":"hang"}`)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if code, err := embed(ctx, `["phone"]`); err == nil {
		t.Errorf("hang answered %d", code)
	}
	set(`{"embed":"ok"}`)
	if code, err := embed(t.Context(), `["water"]`); code != 200 {
		t.Errorf("ok again: %d %v", code, err)
	}
	sent(`["salary","phone","water"]`)
	if code, _, err := do(t.Context(), "POST", control+"/embeds", ""); code != 200 {
		t.Fatal(code, err)
	}
	sent(`[]`)
	if code, _, _ := do(t.Context(), "POST", control+"/ai", `{"embed":"off"}`); code != 400 {
		t.Errorf("an unknown embed mode: %d", code)
	}
}

func TestVectorsOfAllDocumentsAreThereWhenItSaysReady(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	// Filler too, or nothing shows that alike papers of it are not asked about.
	start(t, data, "-docs", "120").stop()
	// As a folder whose documents were never embedded.
	d, err := db.Open(t.Context(), filepath.Join(data, "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM embeddings`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	s := start(t, data)
	var got struct {
		Reindex struct{ Percent int }
	}
	s.send("GET", s.info.URL+"/api/settings/ai", "", &got)
	if got.Reindex.Percent != 100 {
		t.Errorf("ready with %d%% of the vectors", got.Reindex.Percent)
	}
	var sent []string
	s.send("GET", s.info.Control+"/embeds", "", &sent)
	if len(sent) != 0 {
		t.Errorf("sent before anybody searched: %q", sent)
	}
	s.stop()
	alikeAreNotAsked(t, data)
}
