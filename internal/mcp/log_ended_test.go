package mcp

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/seclog"
)

func TestSecurityLogLinesAreWrittenWhenTheCallHasEnded(t *testing.T) {
	f := newFixture(t)
	ended, end := context.WithCancel(context.Background())
	end()
	ts := &tools{Deps: f.Deps, p: f.Alex}
	ts.audit(ended, seclog.UploadLinkIssued, map[string]any{"actor": "Claude"})
	ts.logValueChange(ended, "tag", "delete", f.AlexTag, map[string]any{"name": alexTag})
	entries, _, err := seclog.New(f.DB).List(context.Background(), 0, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("the log holds %+v, %v", entries, err)
	}
}
