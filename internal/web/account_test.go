package web

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/seclog"
)

func TestSigningOutEverywhereElseKeepsOnlyTheCallersSession(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	mine := e.session(t, e.Alex, auth.KindNormal, false)
	other := e.session(t, e.Alex, auth.KindNormal, false)
	sam := e.session(t, e.Sam, auth.KindNormal, false)
	authWantStatus(t, e.do("POST", "/api/sessions/revoke-others", "", mine), http.StatusNoContent)
	authWantStatus(t, e.do("GET", "/api/me", "", mine), http.StatusOK)
	authWantStatus(t, e.do("GET", "/api/me", "", other), http.StatusUnauthorized)
	authWantStatus(t, e.do("GET", "/api/me", "", sam), http.StatusOK)
	e.wantKind(t, seclog.SessionEnded)
}

func TestAPasskeyLinkSessionCannotSignOutTheOtherBrowsers(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	other := e.session(t, e.Sam, auth.KindNormal, false)
	c, _ := e.linkSession(t, e.Sam)
	authWantStatus(t, e.do("POST", "/api/sessions/revoke-others", "", c), http.StatusForbidden)
	authWantStatus(t, e.do("GET", "/api/me", "", other), http.StatusOK)
}

func TestMeListsCollectionsWithAccentsInTheirPlace(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	err := e.DB.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO collections (name) VALUES ('Zoo'), ('Écoles')`); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE groups SET all_collections = 1`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	body := e.do("GET", "/api/me", "", e.session(t, e.Alex, auth.KindNormal, false)).Body.String()
	if at, zoo := strings.Index(body, `"Écoles"`), strings.Index(body, `"Zoo"`); at < 0 || zoo < 0 || at > zoo {
		t.Errorf("collections out of order: %s", body)
	}
}
