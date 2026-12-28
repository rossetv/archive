package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
)

// sweepSession has one row per session route; see sweepCase.
var sweepSession = []sweepCase{
	{Route: "GET /api/me", Allow: []int{http.StatusOK}, Call: authSweepCall("GET", "/api/me", "")},
	{Route: "GET /api/sessions", Allow: []int{http.StatusOK}, Call: authSweepCall("GET", "/api/sessions", "")},
	{Route: "DELETE /api/sessions/{id}", Call: func(f *sweepFixture) *http.Request {
		list, _ := f.Auth.ListSessions(context.Background(), f.Alex)
		return f.as(f.Sam, "DELETE", "/api/sessions/"+strconv.FormatInt(list[0].ID, 10), nil)
	}},
	{Route: "POST /api/sessions/revoke-others", Allow: []int{http.StatusNoContent}, Call: authSweepCall("POST", "/api/sessions/revoke-others", "")},
	{Route: "POST /api/logout/cache", Allow: []int{http.StatusNoContent}, Call: authSweepCall("POST", "/api/logout/cache", "")},
	// Logout ends the session it is called with, so it gets one of its own.
	{Route: "POST /api/logout", Allow: []int{http.StatusNoContent}, Call: func(f *sweepFixture) *http.Request {
		tok, _ := f.Auth.CreateSession(context.Background(), f.Sam, "normal", "192.0.2.9", "test", false)
		r := httptest.NewRequest("POST", "/api/logout", nil)
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		return r
	}},
}
