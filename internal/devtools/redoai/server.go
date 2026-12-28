// Package redoai fakes, in memory, the providers' half-price batch routes and
// the answers reprocessing and suggestions need. It is for the stand-in and
// tests only.
package redoai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Reply answers one item of a batch as the provider's single-call route at path
// answers body.
type Reply func(path string, body []byte) (status int, answer []byte)

// Counts is what the batch routes have been asked to do.
type Counts struct {
	Batches   int `json:"batches"`
	Items     int `json:"items"`
	Cancelled int `json:"cancelled"`
	// Deleted counts OpenAI's files and Anthropic's batches.
	Deleted int `json:"deleted"`
}

type file struct {
	id, name string
	data     []byte
	created  time.Time
	expires  int64
}

type item struct {
	id   string
	body json.RawMessage
}

type batch struct {
	id        string
	anthropic bool
	items     []item
	created   time.Time
	// fate is how the batch ends if it is not one to answer: refuse or toomany.
	fate               string
	cancelled          bool
	ended              bool
	input, out, errs   string
	metadata           map[string]string
	succeeded, errored int
	results            []byte
}

// Server serves the batch routes of both providers and OpenAI's files.
type Server struct {
	reply   Reply
	mux     *http.ServeMux
	mu      sync.Mutex
	mode    string
	fail    int
	seq     int
	files   []*file
	batches []*batch
	counts  Counts
}

// New makes a server that has reply answer the items.
func New(reply Reply) *Server {
	s := &Server{reply: reply, mode: "go", mux: http.NewServeMux()}
	for pattern, h := range map[string]func(http.ResponseWriter, *http.Request){
		"POST /v1/files":                        s.upload,
		"GET /v1/files":                         s.listFiles,
		"GET /v1/files/{id}":                    s.getFile,
		"GET /v1/files/{id}/content":            s.content,
		"DELETE /v1/files/{id}":                 s.deleteFile,
		"POST /v1/batches":                      s.createOpenAI,
		"GET /v1/batches":                       s.list(false),
		"GET /v1/batches/{id}":                  s.get(false),
		"POST /v1/batches/{id}/cancel":          s.cancel(false),
		"POST /v1/messages/batches":             s.createAnthropic,
		"GET /v1/messages/batches":              s.list(true),
		"GET /v1/messages/batches/{id}":         s.get(true),
		"POST /v1/messages/batches/{id}/cancel": s.cancel(true),
		"DELETE /v1/messages/batches/{id}":      s.deleteBatch,
		"GET /v1/messages/batches/{id}/results": s.results,
	} {
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			h(w, r)
		})
	}
	return s
}

// Serves reports whether path is one of the server's.
func (s *Server) Serves(path string) bool {
	for _, p := range []string{"/v1/files", "/v1/batches", "/v1/messages/batches"} {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Set changes how batches go. mode is go, hold (none ends until another mode),
// refuse (the model has no half-price route), toomany (too many tokens wait) or
// lose (the reply to the next create is lost), or empty to leave it. noAnswer,
// unless nil, is how many of the next items fail.
func (s *Server) Set(mode string, noAnswer *int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch mode {
	case "":
	case "go", "hold", "refuse", "toomany", "lose":
		s.mode = mode
	default:
		return fmt.Errorf("batch must be go, hold, refuse, toomany or lose")
	}
	if noAnswer != nil {
		s.fail = *noAnswer
	}
	return nil
}

// Counts says what has been asked of the server so far.
func (s *Server) Counts() Counts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts
}

func (s *Server) id(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s%06d", prefix, s.seq)
}

func send(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

func refuse(w http.ResponseWriter, code int, kind, msg string) {
	w.WriteHeader(code)
	send(w, map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": msg}})
}

func gone(w http.ResponseWriter) { refuse(w, 404, "not_found_error", "stand-in: no such object") }

var customID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func valid(items []item) bool {
	seen := map[string]bool{}
	for _, it := range items {
		if !customID.MatchString(it.id) || seen[it.id] {
			return false
		}
		seen[it.id] = true
	}
	return len(items) > 0
}

// page is the slice of a newest-first list that follows the id after.
func page[T any](all []T, id func(T) string, after string, limit, most, unsaid int) (part []T, more bool) {
	if i := slices.IndexFunc(all, func(v T) bool { return id(v) == after }); i >= 0 {
		all = all[i+1:]
	}
	if limit <= 0 {
		limit = unsaid
	}
	limit = min(limit, most)
	if len(all) > limit {
		return all[:limit], true
	}
	return all, false
}

func listed(data []map[string]any, more bool) map[string]any {
	out := map[string]any{"object": "list", "data": data, "has_more": more, "first_id": nil, "last_id": nil}
	if len(data) > 0 {
		out["first_id"], out["last_id"] = data[0]["id"], data[len(data)-1]["id"]
	}
	return out
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	f, head, err := r.FormFile("file")
	if err != nil || r.FormValue("purpose") != "batch" {
		refuse(w, 400, "invalid_request_error", "stand-in: a file with purpose batch is required")
		return
	}
	defer func() { _ = f.Close() }()
	data, _ := io.ReadAll(f)
	up := s.addFile(head.Filename, data)
	if secs, err := strconv.Atoi(r.FormValue("expires_after[seconds]")); err == nil {
		up.expires = up.created.Unix() + int64(secs)
	}
	send(w, up.object())
}

func (s *Server) addFile(name string, data []byte) *file {
	f := &file{id: s.id("file-"), name: name, data: data, created: time.Now()}
	s.files = append(s.files, f)
	return f
}

func (f *file) object() map[string]any {
	o := map[string]any{"id": f.id, "object": "file", "bytes": len(f.data), "created_at": f.created.Unix(), "filename": f.name, "purpose": "batch"}
	if f.expires != 0 {
		o["expires_at"] = f.expires
	}
	return o
}

func (s *Server) file(id string) *file {
	if i := slices.IndexFunc(s.files, func(f *file) bool { return f.id == id }); i >= 0 {
		return s.files[i]
	}
	return nil
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	all := slices.Clone(s.files)
	slices.Reverse(all)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	part, more := page(all, func(f *file) string { return f.id }, r.URL.Query().Get("after"), limit, 10000, 10000)
	data := []map[string]any{}
	for _, f := range part {
		data = append(data, f.object())
	}
	send(w, listed(data, more))
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	if f := s.file(r.PathValue("id")); f != nil {
		send(w, f.object())
		return
	}
	gone(w)
}

func (s *Server) content(w http.ResponseWriter, r *http.Request) {
	if f := s.file(r.PathValue("id")); f != nil {
		_, _ = w.Write(f.data)
		return
	}
	gone(w)
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.file(id) == nil {
		gone(w)
		return
	}
	s.files = slices.DeleteFunc(s.files, func(f *file) bool { return f.id == id })
	s.counts.Deleted++
	send(w, map[string]any{"id": id, "object": "file", "deleted": true})
}

// add keeps a batch, and drops the reply once where the mode says so.
func (s *Server) add(b *batch) {
	b.created = time.Now()
	if s.mode == "refuse" || s.mode == "toomany" {
		b.fate = s.mode
	}
	s.batches = append(s.batches, b)
	s.counts.Batches++
	s.counts.Items += len(b.items)
}

func (s *Server) lose() {
	if s.mode == "lose" {
		s.mode = "go"
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) createOpenAI(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Input    string            `json:"input_file_id"`
		Endpoint string            `json:"endpoint"`
		Window   string            `json:"completion_window"`
		Metadata map[string]string `json:"metadata"`
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	f := s.file(q.Input)
	if f == nil || q.Endpoint != "/v1/responses" || q.Window != "24h" {
		refuse(w, 400, "invalid_request_error", "stand-in: a batch takes an uploaded file, /v1/responses and 24h")
		return
	}
	var items []item
	for line := range bytes.Lines(f.data) {
		var l struct {
			ID     string          `json:"custom_id"`
			Method string          `json:"method"`
			URL    string          `json:"url"`
			Body   json.RawMessage `json:"body"`
		}
		if json.Unmarshal(line, &l) != nil || l.Method != "POST" || l.URL != q.Endpoint {
			refuse(w, 400, "invalid_request_error", "stand-in: a line of the file is not a POST to the endpoint")
			return
		}
		items = append(items, item{l.ID, l.Body})
	}
	if !valid(items) {
		refuse(w, 400, "invalid_request_error", "stand-in: each line needs its own custom_id")
		return
	}
	b := &batch{id: s.id("batch_"), items: items, input: f.id, metadata: q.Metadata}
	s.add(b)
	s.lose()
	send(w, b.openAI("validating"))
}

func (s *Server) createAnthropic(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Requests []struct {
			ID     string          `json:"custom_id"`
			Params json.RawMessage `json:"params"`
		} `json:"requests"`
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	var items []item
	for _, one := range q.Requests {
		items = append(items, item{one.ID, one.Params})
	}
	switch {
	case !valid(items):
		refuse(w, 400, "invalid_request_error", "stand-in: each request needs its own custom_id")
	case s.mode == "toomany":
		refuse(w, 429, "rate_limit_error", "stand-in: too many requests are waiting")
	default:
		b := &batch{id: s.id("msgbatch_"), anthropic: true, items: items}
		s.add(b)
		s.lose()
		send(w, b.message(r))
	}
}

func (s *Server) find(anthropic bool, id string) *batch {
	if i := slices.IndexFunc(s.batches, func(b *batch) bool { return b.id == id && b.anthropic == anthropic }); i >= 0 {
		return s.batches[i]
	}
	return nil
}

// advance ends a batch that someone looks at, unless it is held.
func (s *Server) advance(b *batch) {
	if b.ended || (s.mode == "hold" && !b.cancelled) {
		return
	}
	b.ended = true
	// Anthropic takes a batch for a model it does not know and fails each item.
	if b.fate != "" && !b.anthropic {
		return
	}
	var out, errs bytes.Buffer
	line := func(to *bytes.Buffer, v any) {
		j, _ := json.Marshal(v)
		to.Write(append(j, '\n'))
	}
	// Backwards, since neither provider promises the order asked in.
	for _, it := range slices.Backward(b.items) {
		status, answer := 0, []byte(nil)
		switch {
		case b.cancelled:
		case b.fate == "refuse":
			var p struct {
				Model string `json:"model"`
			}
			_ = json.Unmarshal(it.body, &p)
			status = http.StatusNotFound
			answer, _ = json.Marshal(map[string]any{"error": map[string]string{"type": "not_found_error", "message": "model: " + p.Model}})
		case s.fail > 0 && s.fail >= b.position(it.id):
			status, answer = 500, []byte(`{"error":{"type":"api_error","message":"stand-in: no answer"}}`)
		case b.anthropic:
			status, answer = s.reply("/v1/messages", it.body)
		default:
			status, answer = s.reply("/v1/responses", it.body)
		}
		ok := status == http.StatusOK
		switch {
		case ok:
			b.succeeded++
		case status != 0:
			b.errored++
		}
		body := json.RawMessage(bytes.TrimSpace(answer))
		if b.anthropic {
			result := map[string]any{"type": "canceled"}
			switch {
			case ok:
				var m map[string]any
				_ = json.Unmarshal(body, &m)
				m["id"], m["type"], m["role"] = "msg_"+it.id, "message", "assistant"
				result = map[string]any{"type": "succeeded", "message": m}
			case status != 0:
				var e struct {
					Error map[string]string `json:"error"`
				}
				_ = json.Unmarshal(body, &e)
				if e.Error["type"] == "" {
					e.Error["type"] = "invalid_request_error"
				}
				result = map[string]any{"type": "errored", "error": map[string]any{"type": "error", "error": e.Error}}
			}
			line(&out, map[string]any{"custom_id": it.id, "result": result})
			continue
		}
		v := map[string]any{"id": "batch_req_" + it.id, "custom_id": it.id, "response": nil, "error": nil}
		if status == 0 {
			v["error"] = map[string]string{"code": "batch_cancelled", "message": "stand-in: cancelled before it was run"}
		} else {
			v["response"] = map[string]any{"status_code": status, "request_id": "req_" + it.id, "body": body}
		}
		if ok {
			line(&out, v)
		} else {
			line(&errs, v)
		}
	}
	if !b.cancelled && b.fate == "" {
		s.fail = max(0, s.fail-len(b.items))
	}
	if b.anthropic {
		b.results = out.Bytes()
		return
	}
	if out.Len() > 0 {
		b.out = s.addFile(b.id+"_output.jsonl", out.Bytes()).id
	}
	if errs.Len() > 0 {
		b.errs = s.addFile(b.id+"_error.jsonl", errs.Bytes()).id
	}
}

// position is the place of an item in its batch, from 1.
func (b *batch) position(id string) int {
	return 1 + slices.IndexFunc(b.items, func(i item) bool { return i.id == id })
}

func (b *batch) openAI(status string) map[string]any {
	o := map[string]any{"id": b.id, "object": "batch", "endpoint": "/v1/responses", "errors": nil, "input_file_id": b.input,
		"completion_window": "24h", "status": status, "output_file_id": nil, "error_file_id": nil, "metadata": b.metadata,
		"created_at": b.created.Unix(), "expires_at": b.created.Add(24 * time.Hour).Unix(),
		"request_counts": map[string]int{"total": len(b.items), "completed": b.succeeded, "failed": b.errored}}
	if b.out != "" {
		o["output_file_id"] = b.out
	}
	if b.errs != "" {
		o["error_file_id"] = b.errs
	}
	return o
}

func (b *batch) status() map[string]any {
	switch {
	case !b.ended && b.cancelled:
		return b.openAI("cancelling")
	case !b.ended:
		return b.openAI("in_progress")
	case b.fate == "":
		if b.cancelled {
			return b.openAI("cancelled")
		}
		return b.openAI("completed")
	}
	o := b.openAI("failed")
	code, msg := "token_limit_exceeded", "Enqueued token limit reached for this model. Please try again once some in_progress batches have been completed."
	if b.fate == "refuse" {
		code, msg = "model_not_found", "stand-in: the provided model is not supported by the Batch API"
	}
	o["errors"] = map[string]any{"object": "list", "data": []map[string]any{{"code": code, "message": msg, "param": nil, "line": nil}}}
	return o
}

func (b *batch) message(r *http.Request) map[string]any {
	n := len(b.items)
	counts := map[string]int{"processing": n, "succeeded": 0, "errored": 0, "canceled": 0, "expired": 0}
	o := map[string]any{"id": b.id, "type": "message_batch", "processing_status": "in_progress", "request_counts": counts,
		"created_at": b.created.UTC().Format(time.RFC3339Nano), "expires_at": b.created.Add(24 * time.Hour).UTC().Format(time.RFC3339Nano),
		"ended_at": nil, "cancel_initiated_at": nil, "archived_at": nil, "results_url": nil}
	if b.cancelled {
		o["processing_status"], o["cancel_initiated_at"] = "canceling", time.Now().UTC().Format(time.RFC3339Nano)
	}
	if b.ended {
		counts["processing"], counts["succeeded"], counts["errored"] = 0, b.succeeded, b.errored
		counts["canceled"] = n - b.succeeded - b.errored
		o["processing_status"], o["ended_at"] = "ended", time.Now().UTC().Format(time.RFC3339Nano)
		o["results_url"] = "http://" + r.Host + "/v1/messages/batches/" + b.id + "/results"
	}
	return o
}

func (s *Server) show(r *http.Request, b *batch) map[string]any {
	if b.anthropic {
		return b.message(r)
	}
	return b.status()
}

func (s *Server) get(anthropic bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		b := s.find(anthropic, r.PathValue("id"))
		if b == nil {
			gone(w)
			return
		}
		s.advance(b)
		send(w, s.show(r, b))
	}
}

func (s *Server) list(anthropic bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var all []*batch
		for _, b := range slices.Backward(s.batches) {
			if b.anthropic == anthropic {
				all = append(all, b)
			}
		}
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		after, most := q.Get("after"), 100
		if anthropic {
			after, most = q.Get("after_id"), 1000
		}
		part, more := page(all, func(b *batch) string { return b.id }, after, limit, most, 20)
		data := []map[string]any{}
		for _, b := range part {
			s.advance(b)
			data = append(data, s.show(r, b))
		}
		send(w, listed(data, more))
	}
}

// cancel answers that the batch is being cancelled; it has ended at the next look.
func (s *Server) cancel(anthropic bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		b := s.find(anthropic, r.PathValue("id"))
		if b == nil {
			gone(w)
			return
		}
		if !b.ended && !b.cancelled {
			b.cancelled = true
			s.counts.Cancelled++
		}
		send(w, s.show(r, b))
	}
}

func (s *Server) deleteBatch(w http.ResponseWriter, r *http.Request) {
	b := s.find(true, r.PathValue("id"))
	switch {
	case b == nil:
		gone(w)
	case !b.ended:
		refuse(w, 400, "invalid_request_error", "stand-in: a batch still going can't be deleted; cancel it first")
	default:
		s.batches = slices.DeleteFunc(s.batches, func(o *batch) bool { return o == b })
		s.counts.Deleted++
		send(w, map[string]any{"id": b.id, "type": "message_batch_deleted"})
	}
}

func (s *Server) results(w http.ResponseWriter, r *http.Request) {
	b := s.find(true, r.PathValue("id"))
	if b == nil || !b.ended {
		gone(w)
		return
	}
	_, _ = w.Write(b.results)
}
