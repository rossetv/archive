package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rossetv/archive/internal/store"
)

func TestFailMapsStoreErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err    error
		status int
		body   string
	}{
		{store.ErrNotFound, http.StatusNotFound, `{"error":"not found"}`},
		{fmt.Errorf("list: %w", store.ErrForbidden), http.StatusForbidden, `{"error":"forbidden"}`},
		{fmt.Errorf("sort: %w", store.ErrInvalid), http.StatusBadRequest, `{"error":"invalid request"}`},
		{errors.New("disk on fire"), http.StatusInternalServerError, `{"error":"internal error"}`},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		Fail(rec, c.err)
		if rec.Code != c.status || rec.Body.String() != c.body+"\n" {
			t.Errorf("%v: got %d %q", c.err, rec.Code, rec.Body.String())
		}
	}
}
