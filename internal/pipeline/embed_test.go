package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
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

func TestTextReadAgainWithoutSearchByMeaningKeepsNothingOfTheOldText(t *testing.T) {
	for name, readAgain := range map[string]func(*testing.T, *env, int64){
		"a re-read": func(t *testing.T, e *env, id int64) { e.rerun(t, id, "text") },
		"the typed text stored again": func(t *testing.T, e *env, id int64) {
			if err := e.p.finishExtract(context.Background(), id, 1, map[int]string{1: "New words"}, nil, false, extractPayload{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "ready")
			e.jobsIdle(t)
			const kept = `SELECT (SELECT COUNT(*) FROM embeddings WHERE document_id = ?1) + (SELECT COUNT(*) FROM passages WHERE document_id = ?1)`
			if e.str(t, kept, id) == "0" {
				t.Fatal("nothing was embedded")
			}
			choice := settings.AIChoice{Provider: "openai", Model: "fake-model"}
			if err := e.set.Put(context.Background(), settings.KeyAI, settings.AI{OCR: choice, Classify: choice}); err != nil {
				t.Fatal(err)
			}
			readAgain(t, e, id)
			e.jobsIdle(t)
			if got := e.str(t, kept, id); got != "0" {
				t.Errorf("%s vectors and passages of the old text are kept", got)
			}
		})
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

func TestAnUploadDoesNotWaitForTheReEmbeddingOfFinishedDocuments(t *testing.T) {
	e := newEnv(t, 0)
	for _, text := range []string{"One", "Two", "Three", "Four"} {
		e.status(t, e.upload(t, text+".pdf", pdfOf(text+" "+billText)), "ready")
	}
	e.jobsIdle(t)

	// Each request to embed is held until the test lets it through.
	asked, pass := make(chan struct{}, 16), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/embeddings" {
			asked <- struct{}{}
			<-pass
		}
		e.fake.serve(w, r)
	}))
	defer srv.Close()
	let := sync.OnceFunc(func() { close(pass) })
	defer let()
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	arrived := func() {
		t.Helper()
		select {
		case <-asked:
		case <-time.After(30 * time.Second):
			t.Fatal("no request to embed")
		}
	}

	e.exec(t, `UPDATE embeddings SET prep = 1`)
	if err := e.p.Reembed(context.Background()); err != nil {
		t.Fatal(err)
	}
	arrived() // both workers are now on a finished document
	arrived()
	id := e.upload(t, "new.pdf", pdfOf("New "+billText))
	pass <- struct{}{}
	arrived() // whatever the freed worker reached an embedding with
	if got := e.str(t, `SELECT COUNT(*) FROM jobs WHERE document_id = ? AND kind = ? AND state = 'done'`, id, KindClassify); got != "1" {
		t.Error("the upload waits behind the re-embedding")
	}
	let()
	e.status(t, id, "ready")
	e.until(t, `SELECT COUNT(*) FROM embeddings WHERE prep = 1`, nil, "0")
	e.jobsIdle(t)
}
