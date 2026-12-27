package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
)

func TestEmbeddingSendsTitleAndSenderWithEachChunkAndThePassagesAlone(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)

	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Input []string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		data := make([]map[string]any, len(body.Input))
		for i := range body.Input {
			v := make([]float32, limits.EmbedDims)
			v[len(sent)+i] = 1
			data[i] = map[string]any{"index": i, "embedding": v}
		}
		sent = append(sent, body.Input...)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	if err := e.p.embed(context.Background(), jobs.Job{DocumentID: id, Kind: KindEmbed}); err != nil {
		t.Fatal(err)
	}

	passage := e.str(t, `SELECT text FROM passages WHERE document_id = ? ORDER BY n LIMIT 1`, id)
	if len(sent) < 2 || !strings.HasPrefix(sent[0], "Electricity bill\nAcme Energy\n") || !slices.Contains(sent, passage) {
		t.Errorf("sent %q", sent)
	}
	// Each passage is stored with its own vector, the one after the chunks'.
	n := e.str(t, `SELECT COUNT(*) FROM passages WHERE document_id = ?`, id)
	chunks := e.str(t, `SELECT COUNT(*) FROM embeddings WHERE document_id = ?`, id)
	var at int
	var blob []byte
	if err := e.db.R.QueryRow(`SELECT vec, (SELECT COUNT(*) FROM embeddings WHERE document_id = ?) FROM passages WHERE document_id = ? AND n = 0`,
		id, id).Scan(&blob, &at); err != nil {
		t.Fatal(err)
	}
	if blob[at] == 0 || n == "0" || chunks == "0" {
		t.Errorf("%s chunks, %s passages, the first passage's vector is not number %d", chunks, n, at)
	}
}

func TestADocumentEmbeddedTheOldWayIsEmbeddedOnceAgain(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.exec(t, `UPDATE embeddings SET prep = 1`)
	requests := func() int {
		e.fake.mu.Lock()
		defer e.fake.mu.Unlock()
		return len(e.fake.embedModels)
	}

	st, err := e.p.ReindexStatus(ctx)
	if err != nil || st.Percent != 0 {
		t.Errorf("status %+v, %v: an old vector is not up to date", st, err)
	}
	before := requests()
	if err := e.p.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	e.until(t, `SELECT COUNT(*) FROM embeddings WHERE prep = 1`, nil, "0")
	e.jobsIdle(t)
	after := requests()
	if after != before+1 {
		t.Errorf("%d requests for one document", after-before)
	}
	if err := e.p.Reembed(ctx); err != nil {
		t.Fatal(err)
	}
	e.jobsIdle(t)
	if got := requests(); got != after {
		t.Errorf("embedded again: %d more requests", got-after)
	}
}
