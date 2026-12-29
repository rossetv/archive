//go:build dev

package main

import (
	"encoding/json"
	"slices"
	"strings"
)

const twoFit = " If two could fit, use the one nearest the top of the first page."

// clearerAnswer answers a request for clearer words for a rule that keeps causing
// questions, and reports false for any other. It rewords the first rule that
// names the detail, once.
func clearerAnswer(message string) (json.RawMessage, bool) {
	type rule struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	}
	var q struct {
		List   string `json:"list"`
		Detail string `json:"detail"`
		Rules  []rule `json:"rules"`
	}
	if json.Unmarshal([]byte(message), &q) != nil || q.List != "questions" || len(q.Rules) == 0 {
		return nil, false
	}
	i := max(0, slices.IndexFunc(q.Rules, func(r rule) bool {
		return strings.Contains(strings.ToLower(r.Text), strings.ToLower(q.Detail))
	}))
	out := map[string]any{"fine": true, "line": 0, "words": "", "reason": ""}
	if r := q.Rules[i]; !strings.HasSuffix(r.Text, twoFit) {
		out = map[string]any{"fine": false, "line": r.N, "words": r.Text + twoFit,
			"reason": "It doesn’t say which one to use when a document shows two."}
	}
	b, _ := json.Marshal(out) // strings and numbers: cannot fail
	return b, true
}
