package web

import "net/http"

// sweepValues has one row per taxonomy values route; see sweepCase.
var sweepValues = append([]sweepCase{
	{Route: "GET /api/values/{kind}", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/values/collection", nil)
	}},
}, valueRows()...)

// valueRows lists each kind of value as Sam, who must not see Alex's.
func valueRows() []sweepCase {
	var rows []sweepCase
	for _, kind := range []string{"sender", "type", "tag", "person", "account"} {
		allow := []int{http.StatusOK}
		// Account is off until a fixture turns it on.
		if kind == "account" {
			allow = append(allow, http.StatusNotFound)
		}
		rows = append(rows, sweepCase{Route: "GET /api/values/{kind}", Allow: allow, Call: func(f *sweepFixture) *http.Request {
			return f.as(f.Sam, "GET", "/api/values/"+kind+"?q=a", nil)
		}})
	}
	return rows
}
