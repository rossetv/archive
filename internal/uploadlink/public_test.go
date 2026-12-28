package uploadlink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
)

// publicLink makes a link for exactly the text's bytes.
func (e *env) publicLink(t *testing.T, text string) Link {
	t.Helper()
	sum := sha256.Sum256([]byte(text))
	l, err := e.s.Create(context.Background(), 1, Options{Filename: "a.pdf", Size: int64(len(text)), SHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

const promised = "%PDF-1.4\npromised\n%%EOF"

func TestAPublicLinkRefusesAnotherSizeUnread(t *testing.T) {
	e := setup(t)
	token := e.publicLink(t, promised).Token
	for name, length := range map[string]int64{"shorter": 3, "longer": 1000, "undeclared": -1} {
		req := request(context.Background(), token, &onEOF{r: strings.NewReader(promised), fn: func() { t.Error(name, "was read") }})
		req.ContentLength = length
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "create_upload_link") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := e.post(token, strings.NewReader(promised)); rec.Code != http.StatusOK {
		t.Fatalf("its own file afterwards: %d %s", rec.Code, rec.Body)
	}
}

func TestAPublicLinkRefusesAnotherUploadOfTheSameSize(t *testing.T) {
	e := setup(t)
	token := e.publicLink(t, promised).Token
	other := strings.Replace(promised, "promised", "swapped!", 1)
	rec := e.post(token, strings.NewReader(other))
	if body := rec.Body.String(); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "not the file") || !strings.Contains(body, "same link") {
		t.Fatalf("%d %s", rec.Code, body)
	}
	if n := e.documents(t); n != 0 {
		t.Fatalf("%d documents from another file", n)
	}
	if rec := e.post(token, strings.NewReader(promised)); rec.Code != http.StatusOK {
		t.Fatalf("its own file afterwards: %d %s", rec.Code, rec.Body)
	}
}

func TestEachKindOfLinkIsToldItsOwnWayToSendAnotherUpload(t *testing.T) {
	e := setup(t)
	app := e.post(e.link(t), strings.NewReader("just text")).Body.String()
	public := e.post(e.publicLink(t, "just text").Token, strings.NewReader("just text")).Body.String()
	if !strings.Contains(app, "send the right file to the same link") || strings.Contains(app, "new link") {
		t.Errorf("app: %s", app)
	}
	if !strings.Contains(public, "new link with its size and SHA-256") {
		t.Errorf("public: %s", public)
	}
}

func TestTheSecurityLogNamesAnUploadsLink(t *testing.T) {
	e := setup(t)
	e.s.Log = seclog.New(e.d)
	l := e.publicLink(t, promised)
	e.post(l.Token, strings.NewReader(promised))
	sum := sha256.Sum256([]byte(l.Token))
	id := hex.EncodeToString(sum[:])[:12]
	var got string
	if err := e.d.R.QueryRow(`SELECT detail FROM security_log`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := `{"bytes":23,"document_id":1,"duplicate":false,"kind":"public","link":"` + id + `","outcome":"stored"}`
	if l.ID != id || got != want {
		t.Fatalf("id %q, line %s", l.ID, got)
	}
}

func TestAnUploadWithNoRoomLeftKeepsItsLinkUncounted(t *testing.T) {
	const max = 1 << 20
	for _, c := range []struct {
		name     string
		underWay int64 // bytes another upload still has to bring
		free     uint64
		code     int
	}{
		{"too little", 0, limits.MinFreeDiskBytes + max - 1, 503},
		{"just enough", 0, limits.MinFreeDiskBytes + max, 200},
		{"taken up by one under way", 1000, limits.MinFreeDiskBytes + max, 503},
	} {
		e := setup(t)
		e.s.Log = seclog.New(e.d)
		e.s.MaxBytes = max
		e.s.Free = func() (uint64, error) { return c.free, nil }
		if c.underWay > 0 {
			e.s.place(&upload{userID: 9, size: c.underWay}, 0)
		}
		token := e.link(t)
		rec := e.post(token, pdf("a"))
		if rec.Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
		var tries int
		if err := e.d.R.QueryRow(`SELECT tries FROM upload_links`).Scan(&tries); err != nil {
			t.Fatal(err)
		}
		if c.code == 503 && (rec.Header().Get("Retry-After") != "30" || !strings.Contains(rec.Body.String(), "wait and send to the same link") || tries != 0 ||
			!slices.ContainsFunc(e.logged(t), func(l string) bool { return strings.Contains(l, `"outcome":"no room"`) })) {
			t.Errorf("%s: %v %s, %d tries, log %v", c.name, rec.Header(), rec.Body, tries, e.logged(t))
		}
	}
}
