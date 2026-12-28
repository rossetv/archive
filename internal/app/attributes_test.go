package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/web"
)

// aboutServer files as fakeAIServer does, and names what a document is about
// wherever the form asks for it.
func aboutServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, _ := io.ReadAll(r.Body)
		answer := map[string]any{"title": "Electricity bill", "date": "2024-03-01", "sender": "Acme Energy", "type": "Bill",
			"tags": []string{}, "people": []string{}, "note": "", "matched_collection_rules": []int64{},
			"confidence": "high", "reason": "", "doubts": []any{}}
		if strings.Contains(string(asked), `"about":`) {
			answer["about"] = "Car"
		}
		text, _ := json.Marshal(answer)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
			"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// as calls the app's handler signed in as the person with that session.
func (f *fixture) as(t *testing.T, session, method, path, body string) string {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: web.SessionCookie, Value: session})
	r.Header.Set(web.CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(w, r)
	if w.Code >= 300 {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w.Body.String()
}

func (f *fixture) eventually(t *testing.T, what, query string, args ...any) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		var n int
		if err := f.app.DB.R.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAnAttributeIsFilledAndTriedWithoutARestart(t *testing.T) {
	srv := aboutServer(t)
	f := newFixture(t, func(c *Config) { c.AIOptions = append(c.AIOptions, ai.WithBaseURL(srv.URL)) })
	ctx := context.Background()
	id := f.upload(t, "bill.pdf", textPDF("Invoice from Acme Energy for the Car"))
	f.settled(t, f.alex, id)
	session, err := f.app.Auth.CreateSession(ctx, f.alex.UserID, auth.KindNormal, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}

	f.as(t, session, "PATCH", "/api/attributes/about", `{"on":true}`)
	f.eventually(t, "the form was not tried after an attribute was turned on", `SELECT COUNT(*) FROM form_trials`)
	// The fake has no batch routes, so the run is at full price.
	if err := f.app.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO no_half_price (provider, model, at) VALUES ('openai', 'fake-model', ?)`, time.Now().Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const subjects = `"subjects":[{"key":"about","way":"fill"}]`
	var estimate api.Estimate
	if err := json.Unmarshal([]byte(f.as(t, session, "POST", "/api/reprocess/estimate", "{"+subjects+"}")), &estimate); err != nil {
		t.Fatal(err)
	}
	f.as(t, session, "POST", "/api/reprocess", "{"+subjects+`,"agreed":"`+estimate.Agreed+`"}`)
	f.eventually(t, "the fill was not done", `SELECT COUNT(*) FROM attribute_values v JOIN document_values d ON d.value_id = v.id WHERE d.document_id = ? AND v.name = 'Car'`, id)
	f.as(t, session, "GET", "/api/activity", "")

	choice := settings.AIChoice{Provider: "openai", Model: "another-model"}
	if err := f.app.Settings.Put(ctx, settings.KeyAI, settings.AI{OCR: choice, Classify: choice}); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "the form was not tried with the new model", `SELECT COUNT(*) FROM form_trials WHERE model = 'another-model'`)

	f.app.Health.SetFailed(health.Attributes, "", "OpenAI refused your attributes", "")
	warnings := f.app.warnings(ctx, f.alex)
	if len(warnings) != 1 || warnings[0].Link != "#/settings/attributes" {
		t.Fatalf("warnings %+v", warnings)
	}
}
