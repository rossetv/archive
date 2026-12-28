package web

import (
	"fmt"
	"net/http"
	"strings"
)

// sweepLibrary has one row per library route; see sweepCase.
var sweepLibrary = []sweepCase{
	{Route: "GET /api/documents", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/documents?q=energy&sort=title", nil)
	}},
	{Route: "GET /api/documents", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/documents?q=alex-only+Acme&sort=best", nil)
	}},
	{Route: "GET /api/documents/ids", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/documents/ids?q=energy&sender=9001&sort=title", nil)
	}},
	{Route: "GET /api/facets", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/facets?q=energy&sender=9001&tag=9001", nil)
	}},
	{Route: "GET /api/facets", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/facets", nil)
	}},
	{Route: "GET /api/desk", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/desk?today=2026-01-01", nil)
	}},
	{Route: "GET /api/piles", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/piles", nil)
	}},
	{Route: "GET /api/piles", Allow: []int{http.StatusNotFound}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", fmt.Sprintf("/api/piles?of=%d", f.AlexDoc), nil)
	}},
	{Route: "GET /api/search/read", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/search/read?q=acme+energy+bil", nil)
	}},
	{Route: "POST /api/search/close", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/search/close?sender=9001", strings.NewReader(`{"text":"energy bill"}`))
	}},
	{Route: "GET /api/arrivals", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/arrivals", nil)
	}},
}
