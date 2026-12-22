package web

import "net/http"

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
	{Route: "GET /api/arrivals", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/arrivals", nil)
	}},
}
