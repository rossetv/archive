package web

import "net/http"

// sweepActivity has one row per activity route; see sweepCase. Sam is not an
// admin, so held mail is refused.
var sweepActivity = []sweepCase{
	{Route: "GET /api/activity", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/activity", nil)
	}},
	{Route: "GET /api/changes/{id}/{first}", Allow: []int{http.StatusNotFound}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/changes/nosuch/nosuch", nil)
	}},
	{Route: "GET /api/changes/{id}/papers", Allow: []int{http.StatusNotFound}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/changes/nosuch/papers", nil)
	}},
	{Route: "POST /api/changes/{batch}/undo", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/changes/nosuchbatch/undo", nil)
	}},
	{Route: "POST /api/changes/{id}/{first}/undo", Allow: []int{http.StatusNotFound}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/changes/nosuch/nosuch/undo", nil)
	}},
	{Route: "POST /api/held/{id}/accept", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/held/7/accept", alexBody(`{"user_id":1}`))
	}},
	{Route: "POST /api/held/{id}/allow", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/held/7/allow", alexBody(`{"user_id":1}`))
	}},
	{Route: "POST /api/held/{id}/drop", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/held/7/drop", nil)
	}},
	{Route: "POST /api/held/{id}/undrop", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/held/7/undrop", nil)
	}},
	{Route: "GET /api/held/{id}/text", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/held/7/text", nil)
	}},
	{Route: "GET /api/held/{id}/files", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/held/7/files", nil)
	}},
	{Route: "GET /api/held/{id}/files/{n}/preview", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/held/7/files/0/preview", nil)
	}},
}
