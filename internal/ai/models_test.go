package ai

import (
	"context"
	"testing"
)

func TestModelListSuggestsFirstAndHidesWhatCannotWork(t *testing.T) {
	s, _ := serve(t, 200, `{"data":[{"id":"text-embedding-ada-002"},{"id":"gpt-4"},{"id":"gpt-3.5-turbo"},{"id":"gpt-4-turbo"},
		{"id":"o3-mini"},{"id":"gpt-4o"},{"id":"gpt-99-new"},{"id":"text-embedding-3-large"},{"id":"text-embedding-3-small"},{"id":"gpt-6.1-terra"}]}`, nil)
	ms, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Model{}
	for _, m := range ms {
		got[m.ID] = m
	}
	for _, id := range []string{"text-embedding-ada-002", "gpt-4", "gpt-3.5-turbo", "gpt-4-turbo"} {
		if _, ok := got[id]; ok {
			t.Errorf("%s is offered", id)
		}
	}
	// A model the list does not know is kept, and not suggested.
	if m, ok := got["gpt-99-new"]; !ok || m.Recommended {
		t.Errorf("unknown model = %+v, offered %v", m, ok)
	}
	if !got["o3-mini"].NoImages || got["gpt-4o"].NoImages {
		t.Errorf("image support: o3-mini %+v, gpt-4o %+v", got["o3-mini"], got["gpt-4o"])
	}
	if ms[0].ID != "gpt-6.1-terra" || !ms[0].Recommended || ms[1].ID != "text-embedding-3-small" || !ms[1].Recommended {
		t.Errorf("first two = %+v", ms[:2])
	}
}
