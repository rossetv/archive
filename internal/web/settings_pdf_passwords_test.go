package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
)

func pdfPasswordEnv(t *testing.T) (*settingsEnv, *fakeUnlock) {
	t.Helper()
	e := newSettingsEnv(t)
	u := newFakeUnlock(e.f)
	e.deps.Unlock = u
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	return e, u
}

const pdfPasswordPath = "/api/me/pdf-passwords"

func TestPDFPasswordsAreListedAndForgottenByTheirOwnerAlone(t *testing.T) {
	e, u := pdfPasswordEnv(t)
	one := pdfPasswordPath + "/" + strconv.Itoa(alexPasswordID)
	body := e.ok(t, http.StatusOK, "GET", pdfPasswordPath, "")
	if !strings.Contains(body, alexPasswordFrom) {
		t.Errorf("Alex's list: %s", body)
	}
	if rec := e.do(e.f.Sam, "GET", pdfPasswordPath, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"passwords":[]}` {
		t.Errorf("Sam's list: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(e.f.Sam, "DELETE", one, ""); rec.Code != http.StatusNotFound {
		t.Errorf("Sam removes Alex's: %d %s", rec.Code, rec.Body)
	}
	e.ok(t, http.StatusNoContent, "DELETE", one, "")
	if want := "forget 31 by " + strconv.FormatInt(e.f.Alex, 10); !slices.Contains(u.calls, want) {
		t.Errorf("asked %v, want %q", u.calls, want)
	}
}

func TestPDFPasswordRoutesAreNotForStrangersOrRecovery(t *testing.T) {
	e, u := pdfPasswordEnv(t)
	for method, path := range map[string]string{"GET": pdfPasswordPath, "DELETE": pdfPasswordPath + "/31"} {
		r := e.f.as(e.f.Alex, method, path, nil)
		r.Header.Del("Cookie")
		if rec := serve(e.h, r); rec.Code != http.StatusUnauthorized {
			t.Errorf("signed out, %s: %d", method, rec.Code)
		}
	}
	if len(u.calls) != 0 {
		t.Errorf("asked the service: %v", u.calls)
	}
	n := 0
	for _, rt := range Routes(Areas{Settings: SettingsArea(e.deps)}).Routes() {
		if strings.HasPrefix(rt.Pattern, pdfPasswordPath) {
			n++
			if rt.Recovery || rt.Public || rt.Perm != authz.Perm(0) {
				t.Errorf("%s: recovery %v public %v perm %v", rt.Key(), rt.Recovery, rt.Public, rt.Perm)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d routes", n)
	}
}

func TestPDFPasswordListFitsItsGoldenShape(t *testing.T) {
	e, _ := pdfPasswordEnv(t)
	got := e.ok(t, http.StatusOK, "GET", pdfPasswordPath, "")
	// The golden's values differ from the stand-in's only in these.
	got = strings.NewReplacer(`"id":31`, `"id":3`, alexPasswordFrom, "Acme Ltd and 2 more").Replace(got)
	if !sameJSON(t, []byte(got), "pdf_passwords.json") {
		t.Errorf("%s", got)
	}
}

func TestPDFPasswordRoutesWithoutAServiceAreNotThere(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, http.StatusNotFound, "GET", pdfPasswordPath, "")
	e.ok(t, http.StatusNotFound, "DELETE", pdfPasswordPath+"/31", "")
}
