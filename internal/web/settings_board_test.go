package web

import (
	"strings"
	"testing"
)

// A settings manager need not see every collection: Alex does not see Sam's.
func TestTheLetterAndExamplesRoutesHideWhatASettingsManagerDoesNotSee(t *testing.T) {
	e := newSettingsEnv(t)
	for _, q := range []struct {
		sql string
		doc int64
	}{
		{"UPDATE documents SET source = 'email', note = 'mine' WHERE id = ?", e.f.AlexDoc},
		{"UPDATE documents SET source = 'email', note = 'theirs', created_at = 2 WHERE id = ?", e.f.SamDoc},
	} {
		if _, err := e.f.DB.W.Exec(q.sql, q.doc); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{"/api/settings/letter": alexTitle, "/api/attributes/examples": "mine"} {
		body := e.ok(t, 200, "GET", path, "")
		if !strings.Contains(body, want) || strings.Contains(body, "Sam water bill") || strings.Contains(body, "theirs") {
			t.Errorf("%s answers %s", path, body)
		}
	}
}
