package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
)

// compressOver is the size above which a JSON answer is worth compressing.
const compressOver = 1024

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, param, _ := strings.Cut(part, ";")
		if strings.TrimSpace(coding) != "gzip" {
			continue
		}
		q, ok := strings.CutPrefix(strings.TrimSpace(param), "q=")
		weight, err := strconv.ParseFloat(q, 64)
		return !ok || err != nil || weight > 0
	}
	return false
}

// compress gzips large JSON answers to GET /api requests. Answers to POST are
// left alone, as some carry secrets, and so is everything that is not JSON
// shown to the app: images and downloads.
func compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/") || !acceptsGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		jw := &jsonWriter{ResponseWriter: w}
		next.ServeHTTP(jw, r)
		jw.finish()
	})
}

// jsonWriter holds back a JSON answer until its size is known and passes
// anything else straight through.
type jsonWriter struct {
	http.ResponseWriter
	status int // 0 until the headers are decided on
	held   *bytes.Buffer
}

func (w *jsonWriter) WriteHeader(status int) {
	if w.status != 0 || status < http.StatusOK {
		return
	}
	w.status = status
	h := w.Header()
	if strings.HasPrefix(h.Get("Content-Type"), "application/json") && h.Get("Content-Disposition") == "" && h.Get("Content-Encoding") == "" {
		w.held = &bytes.Buffer{}
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *jsonWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.held != nil {
		return w.held.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

// ReadFrom keeps the server's copy shortcut for downloads.
func (w *jsonWriter) ReadFrom(src io.Reader) (int64, error) {
	w.WriteHeader(http.StatusOK)
	if w.held != nil {
		return w.held.ReadFrom(src)
	}
	return io.Copy(w.ResponseWriter, src)
}

func (w *jsonWriter) finish() {
	if w.held == nil {
		return
	}
	h := w.Header()
	h.Add("Vary", "Accept-Encoding")
	body := w.held.Bytes()
	if len(body) <= compressOver {
		w.ResponseWriter.WriteHeader(w.status)
		_, _ = w.ResponseWriter.Write(body)
		return
	}
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	w.ResponseWriter.WriteHeader(w.status)
	zw, err := gzip.NewWriterLevel(w.ResponseWriter, gzip.BestSpeed)
	if err == nil {
		_, err = zw.Write(body)
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		slog.Debug("web: send compressed answer", "err", err)
	}
}
