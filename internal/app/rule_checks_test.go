package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

func TestARuleIsCheckedWithNobodyThereAndAgainAfterAnAttributeChanges(t *testing.T) {
	asked := make(chan string, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked <- string(body)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	f := newFixture(t, func(c *Config) {
		c.AIOptions = []ai.Option{ai.WithBaseURL(srv.URL)}
		c.RuleLookDelay = 10 * time.Millisecond
	})
	attrs := f.app.Maintenance.Attributes.(*attrchange.Service)
	// The next look without a wake is an hour away.
	for _, c := range []struct{ rule, attribute string }{{"Spell out the currency.", "Team"}, {"Keep titles short.", "Club"}} {
		if _, err := f.app.DB.W.Exec(`INSERT INTO classification_rules (position, text) VALUES (99, ?)`, c.rule); err != nil {
			t.Fatal(err)
		}
		if _, err := attrs.Add(context.Background(), f.alex, attrchange.New{Name: c.attribute, Kind: attributes.Text, Rule: "Its name."}); err != nil {
			t.Fatal(err)
		}
		timeout := time.After(10 * time.Second)
		for body := ""; !strings.Contains(body, "rule_to_check") || !strings.Contains(body, c.rule); {
			select {
			case body = <-asked:
			case <-timeout:
				t.Fatalf("never asked about %q", c.rule)
			}
		}
	}
}
