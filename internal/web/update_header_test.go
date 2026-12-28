package web

import (
	"strings"
	"testing"
)

// A page left open tells an update by this, so it must name the same release as the addresses the shell hands out.
func TestAPIAnswersNameTheReleaseTheShellIsServedUnder(t *testing.T) {
	t.Parallel()
	h := staticServer(t, staticTree())
	want := strings.Split(prefixOf(t, h), "/")[2]
	for _, path := range []string{"/api/me", "/api/nothing"} {
		if got := get(h, path).Header().Get("Archive-Version"); got != want {
			t.Errorf("%s: version %q, want %q", path, got, want)
		}
	}
}
