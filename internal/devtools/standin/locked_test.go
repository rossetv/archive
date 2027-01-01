//go:build dev

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/pdf"
)

func TestEveryLockedSampleOpensWithItsPasswordAlone(t *testing.T) {
	t.Parallel()
	engine := pdf.New()
	t.Cleanup(func() { _ = engine.Close() })

	type sample struct {
		password string
		data     []byte
	}
	samples := map[string]sample{}
	for _, s := range lockedSamples {
		samples[s.file] = sample{s.password, lockedPDF(makePaper(s.n, 1), s.password)}
	}
	for _, p := range lockedPapers() {
		samples[p.file] = sample{p.password, p.pdf()}
	}
	for kind, password := range map[string]string{"locked": "heron", "locked-tide": "tide"} {
		a, _, err := (&control{}).attach(t.Context(), kind)
		if err != nil {
			t.Fatal(err)
		}
		samples[kind] = sample{password, a.data}
	}

	dir := t.TempDir()
	for name, s := range samples {
		locked, copied := filepath.Join(dir, name), filepath.Join(dir, "copy of "+name+".pdf")
		if err := os.WriteFile(locked, s.data, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, wrong := range []string{"", "wrong", strings.ToUpper(s.password), map[string]string{"heron": "tide", "tide": "heron"}[s.password]} {
			if _, err := engine.Unlock(t.Context(), locked, wrong, &bytes.Buffer{}); !errors.Is(err, pdf.ErrEncrypted) {
				t.Errorf("%s with %q: %v", name, wrong, err)
			}
		}
		var b bytes.Buffer
		if _, err := engine.Unlock(t.Context(), locked, s.password, &b); err != nil {
			t.Errorf("%s with its password: %v", name, err)
			continue
		}
		if err := os.WriteFile(copied, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		before, err := engine.Looks(t.Context(), locked, s.password)
		if err != nil {
			t.Fatal(err)
		}
		after, err := engine.Looks(t.Context(), copied, "")
		if err != nil || !pdf.SameLooks(before, after) {
			t.Errorf("%s: the copy does not look the same: %v", name, err)
		}
	}
}

func TestLockedPapersWaitUntilTheirPasswordIsTyped(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), "-household", "-locked")
	defer s.stop()

	waiting := s.list("status=needs&sort=added&limit=100")
	if waiting.Total != 29 || waiting.Documents[0].File != "Payslip 2026-12.pdf" {
		t.Fatalf("%d wait, the first %+v", waiting.Total, waiting.Documents[0])
	}
	ids := map[string]int64{}
	for _, d := range waiting.Documents {
		ids[d.File] = d.ID
	}

	var who struct{ Robin struct{ Session string } }
	b, err := os.ReadFile(filepath.Join(s.data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &who); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(s.ctx, "POST", fmt.Sprintf("%s/api/documents/%d/unlock", s.info.URL, ids["Payslip 2026-12.pdf"]), strings.NewReader(`{"password":"heron"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "__Host-archive="+who.Robin.Session)
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("Robin, who may only view: %d", res.StatusCode)
	}

	unlock := func(file, password string, opened, left int) {
		t.Helper()
		var out api.UnlockResponse
		s.send("POST", fmt.Sprintf("%s/api/documents/%d/unlock", s.info.URL, ids[file]), fmt.Sprintf(`{"password":%q}`, password), &out)
		for out.Try != "" {
			key := out.Try
			out = api.UnlockResponse{}
			s.send("GET", s.info.URL+"/api/unlocks/"+key, "", &out)
		}
		if len(out.Opened) != opened || out.Left != left {
			t.Fatalf("%s: %d opened, %d left, want %d and %d", password, len(out.Opened), out.Left, opened, left)
		}
	}
	unlock("Payslip 2026-12.pdf", "heron", 24, 2)
	unlock("Brightwater 2026-10.pdf", "tide", 2, 0)

	for deadline := time.Now().Add(time.Minute); s.list("status=processing").Total > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still being read")
		}
	}
	filed := map[int64]api.DocumentRow{}
	for _, d := range s.list("status=ready&sort=added&limit=100").Documents {
		filed[d.ID] = d
	}
	for _, p := range lockedPapers() {
		d := filed[ids[p.file]]
		if d.Title != p.title || d.Sender == nil || d.Sender.Name != p.sender || d.Date != p.date.Format(time.DateOnly) {
			t.Errorf("%s was filed as %+v", p.file, d)
		}
	}
}
