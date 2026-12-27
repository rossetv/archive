//go:build dev

package main

import (
	"net/http"
	"strings"
	"testing"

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
