package web

import (
	"net/http"
	"strings"
)

// sweepTrash has one row per Trash route; see sweepCase. Sam may see his own
// Trash but not empty it.
var sweepTrash = []sweepCase{
	{Route: "GET /api/trash", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/trash", nil)
	}},
	{Route: "POST /api/trash/empty", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/trash/empty", nil)
	}},
	{Route: "POST /api/trash/agree", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/trash/agree", strings.NewReader(`{"ids":[1]}`))
	}},
	{Route: "POST /api/trash/ask-again", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/trash/ask-again", strings.NewReader(`{"ids":[1]}`))
	}},
}
