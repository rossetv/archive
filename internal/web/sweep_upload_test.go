package web

import "net/http"

// sweepUpload has one row per upload route; see sweepCase. An empty upload is
// refused before anything is stored.
var sweepUpload = []sweepCase{
	{Route: "POST /api/documents", Allow: []int{http.StatusBadRequest}, Call: func(f *sweepFixture) *http.Request {
		body, ct := multipartBody()
		r := f.as(f.Sam, "POST", "/api/documents", body)
		r.Header.Set("Content-Type", ct)
		return r
	}},
}
