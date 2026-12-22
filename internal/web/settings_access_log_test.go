package web

import (
	"strings"
	"testing"
)

func TestAnEmptyActivityBadgeIsSentAsZero(t *testing.T) {
	e := newDocsEnv(t)
	rec := e.call(e.Robin, "GET", "/api/arrivals", nil)
	if !strings.Contains(rec.Body.String(), `"activity_count":0`) {
		t.Errorf("arrivals = %d %s", rec.Code, rec.Body)
	}
}
