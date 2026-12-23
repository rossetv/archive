//go:build dev

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestADoubtfulAnswerLeavesTheSamplesNextAnswerAsItWas(t *testing.T) {
	t.Cleanup(func() { fake.set("ok", 0) })
	ask := func(mode string) string {
		fake.set(mode, 0)
		rec := httptest.NewRecorder()
		fakeAI(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"{\"file_name\":\"`+pageSamples[0].file+`\"}"}`)))
		var out struct {
			Output []struct{ Content []struct{ Text string } }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Output) != 1 || len(out.Output[0].Content) != 1 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return out.Output[0].Content[0].Text
	}
	before := ask("ok")
	if doubtful := ask("doubt"); doubtful == before {
		t.Fatal("the doubt mode changed nothing")
	}
	if after := ask("ok"); after != before {
		t.Errorf("after a doubtful answer:\n%s\nbefore it:\n%s", after, before)
	}
}
