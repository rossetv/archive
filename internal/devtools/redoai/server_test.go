package redoai

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fake answers every item, refusing the one whose body says so.
func fake(path string, body []byte) (int, []byte) {
	if bytes.Contains(body, []byte("refuse me")) {
		return 400, []byte(`{"error":{"message":"no"}}`)
	}
	return 200, []byte(`{"path":"` + path + `","usage":{"input_tokens":3}}`)
}

type client struct {
	t   *testing.T
	s   *Server
	url string
}

func serve(t *testing.T) client {
	s := New(fake)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return client{t, s, srv.URL}
}

func (c client) do(method, path, contentType string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.url+path, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, nil
}

// object calls a route that answers one JSON object with status.
func (c client) object(status int, method, path, body string) map[string]any {
	c.t.Helper()
	code, b, err := c.do(method, path, "application/json", []byte(body))
	var out map[string]any
	if err != nil || code != status || json.Unmarshal(b, &out) != nil {
		c.t.Fatalf("%s %s: %d %s %v", method, path, code, b, err)
	}
	return out
}

// lines reads a JSONL answer by custom_id.
func (c client) lines(path string) map[string]string {
	c.t.Helper()
	code, b, err := c.do("GET", path, "", nil)
	if err != nil || code != 200 {
		c.t.Fatalf("%s: %d %s %v", path, code, b, err)
	}
	out := map[string]string{}
	for line := range strings.Lines(string(b)) {
		var v struct {
			ID string `json:"custom_id"`
		}
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			c.t.Fatal(err)
		}
		out[v.ID] = line
	}
	return out
}

func (c client) upload(ids ...string) string {
	c.t.Helper()
	var file, form bytes.Buffer
	for _, id := range ids {
		body := `{"model":"m"}`
		if id == "bad" {
			body = `{"input":"refuse me"}`
		}
		file.WriteString(`{"custom_id":"` + id + `","method":"POST","url":"/v1/responses","body":` + body + "}\n")
	}
	m := multipart.NewWriter(&form)
	_ = m.WriteField("purpose", "batch")
	f, _ := m.CreateFormFile("file", "token.jsonl")
	_, _ = f.Write(file.Bytes())
	_ = m.Close()
	code, b, err := c.do("POST", "/v1/files", m.FormDataContentType(), form.Bytes())
	var out struct{ ID string }
	if err != nil || code != 200 || json.Unmarshal(b, &out) != nil || out.ID == "" {
		c.t.Fatalf("upload: %d %s %v", code, b, err)
	}
	return out.ID
}

func (c client) create(token string, ids ...string) (int, []byte, error) {
	in := c.upload(ids...)
	return c.do("POST", "/v1/batches", "application/json",
		[]byte(`{"input_file_id":"`+in+`","endpoint":"/v1/responses","completion_window":"24h","metadata":{"token":"`+token+`"}}`))
}

func (c client) batch(token string, ids ...string) string {
	c.t.Helper()
	code, b, err := c.create(token, ids...)
	var out struct{ ID string }
	if err != nil || code != 200 || json.Unmarshal(b, &out) != nil {
		c.t.Fatalf("create: %d %s %v", code, b, err)
	}
	return out.ID
}

func set(t *testing.T, s *Server, mode string, noAnswer int) {
	t.Helper()
	if err := s.Set(mode, &noAnswer); err != nil {
		t.Fatal(err)
	}
}

func TestAHeldBatchEndsOnGoWithAnswersAndErrorsApart(t *testing.T) {
	t.Parallel()
	c := serve(t)
	set(t, c.s, "hold", 0)
	id := c.batch("tok", "one", "bad", "two")
	if got := c.object(200, "GET", "/v1/batches/"+id, ""); got["status"] != "in_progress" || got["output_file_id"] != nil {
		t.Fatalf("held: %v", got)
	}
	set(t, c.s, "go", 1)
	got := c.object(200, "GET", "/v1/batches/"+id, "")
	if got["status"] != "completed" || got["metadata"].(map[string]any)["token"] != "tok" {
		t.Fatalf("ended: %v", got)
	}
	out := c.lines("/v1/files/" + got["output_file_id"].(string) + "/content")
	errs := c.lines("/v1/files/" + got["error_file_id"].(string) + "/content")
	if len(out) != 1 || !strings.Contains(out["two"], `"input_tokens":3`) {
		t.Errorf("answers: %v", out)
	}
	if !strings.Contains(errs["one"], `"status_code":500`) || !strings.Contains(errs["bad"], `"status_code":400`) {
		t.Errorf("errors: %v", errs)
	}
	for _, key := range []string{"input_file_id", "output_file_id", "error_file_id"} {
		c.object(200, "DELETE", "/v1/files/"+got[key].(string), "")
		c.object(404, "DELETE", "/v1/files/"+got[key].(string), "")
	}
	if want := (Counts{Batches: 1, Items: 3, Deleted: 3}); c.s.Counts() != want {
		t.Errorf("counts %+v", c.s.Counts())
	}
}

func TestBatchesAreListedNewestFirstInPages(t *testing.T) {
	t.Parallel()
	c := serve(t)
	first, second := c.batch("a", "x"), c.batch("b", "x")
	page := c.object(200, "GET", "/v1/batches?limit=1", "")
	if page["first_id"] != second || page["has_more"] != true {
		t.Fatalf("first page: %v", page)
	}
	page = c.object(200, "GET", "/v1/batches?limit=1&after="+second, "")
	if page["first_id"] != first || page["has_more"] != false {
		t.Fatalf("second page: %v", page)
	}
}

func TestTheSwitchesRefuseOverfillAndLoseABatch(t *testing.T) {
	t.Parallel()
	for mode, code := range map[string]string{"refuse": "model_not_found", "toomany": "token_limit_exceeded"} {
		c := serve(t)
		set(t, c.s, mode, 0)
		id := c.batch("tok", "x")
		got := c.object(200, "GET", "/v1/batches/"+id, "")
		if got["status"] != "failed" || !strings.Contains(string(must(json.Marshal(got["errors"]))), code) {
			t.Errorf("%s: %v", mode, got)
		}
	}
	c := serve(t)
	set(t, c.s, "lose", 0)
	if _, _, err := c.create("lost", "x"); err == nil {
		t.Fatal("the reply was not lost")
	}
	c.batch("kept", "x")
	if data := c.object(200, "GET", "/v1/batches", "")["data"].([]any); len(data) != 2 {
		t.Errorf("the lost batch is not there to be found: %v", data)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

const two = `{"requests":[{"custom_id":"t-1","params":{}},{"custom_id":"t-2","params":{}}]}`

func TestAnAnthropicBatchShowsResultsAndCanBeDeletedOnlyOnceEnded(t *testing.T) {
	t.Parallel()
	c := serve(t)
	set(t, c.s, "hold", 0)
	id := c.object(200, "POST", "/v1/messages/batches", two)["id"].(string)
	path := "/v1/messages/batches/" + id
	c.object(404, "GET", path+"/results", "")
	c.object(400, "DELETE", path, "")
	if got := c.object(200, "POST", path+"/cancel", ""); got["processing_status"] != "canceling" {
		t.Fatalf("cancelling: %v", got)
	}
	got := c.object(200, "GET", path, "")
	if got["processing_status"] != "ended" || got["results_url"] != c.url+path+"/results" {
		t.Fatalf("after cancel: %v", got)
	}
	if res := c.lines(path + "/results"); len(res) != 2 || !strings.Contains(res["t-1"], `"type":"canceled"`) {
		t.Errorf("results: %v", res)
	}
	c.object(200, "DELETE", path, "")
	c.object(404, "GET", path, "")
	if want := (Counts{Batches: 1, Items: 2, Cancelled: 1, Deleted: 1}); c.s.Counts() != want {
		t.Errorf("counts %+v", c.s.Counts())
	}
}

func TestARefusedModelsAnthropicBatchIsTakenAndEachItemErrs(t *testing.T) {
	t.Parallel()
	c := serve(t)
	set(t, c.s, "refuse", 0)
	id := c.object(200, "POST", "/v1/messages/batches", `{"requests":[{"custom_id":"t-1","params":{"model":"m-1"}}]}`)["id"].(string)
	got := c.object(200, "GET", "/v1/messages/batches/"+id, "")
	if got["processing_status"] != "ended" {
		t.Fatalf("%v", got)
	}
	res := c.lines("/v1/messages/batches/" + id + "/results")["t-1"]
	if !strings.Contains(res, `"type":"not_found_error"`) || !strings.Contains(res, `"message":"model: m-1"`) || strings.Contains(res, "usage") {
		t.Errorf("result: %s", res)
	}
}

func TestAnAnthropicBatchThatIsAnsweredCarriesEachMessage(t *testing.T) {
	t.Parallel()
	c := serve(t)
	id := c.object(200, "POST", "/v1/messages/batches", two)["id"].(string)
	set(t, c.s, "", 1)
	c.object(200, "GET", "/v1/messages/batches/"+id, "")
	res := c.lines("/v1/messages/batches/" + id + "/results")
	if !strings.Contains(res["t-1"], `"type":"errored"`) || !strings.Contains(res["t-2"], `"type":"succeeded"`) || !strings.Contains(res["t-2"], `"path":"/v1/messages"`) {
		t.Errorf("results: %v", res)
	}
}
