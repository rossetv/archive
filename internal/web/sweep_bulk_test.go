package web

import (
	"fmt"
	"net/http"
)

// sweepBulk has one row per bulk route; see sweepCase. Alex's document is
// skipped, so the call succeeds and changes nothing.
var sweepBulk = []sweepCase{
	{Route: "POST /api/bulk", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/bulk", alexBody(fmt.Sprintf(`{"ids":[%d],"op":"add_tag","value":{"name":"mine"}}`, f.AlexDoc)))
	}},
	{Route: "POST /api/bulk/{batch}/undo", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", "/api/bulk/nosuchbatch/undo", nil)
	}},
}
