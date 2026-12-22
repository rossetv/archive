package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/rossetv/archive/internal/store"
)

// JSON writes v as the response body with the given status.
func JSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("web: encode response", "err", err)
		status, b = http.StatusInternalServerError, []byte(`{"error":"internal error"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n'))
}

// Error writes {"error": msg} with the given status.
func Error(w http.ResponseWriter, status int, msg string) {
	JSON(w, status, map[string]string{"error": msg})
}

// Fail answers for err: a missing or out-of-scope record is 404, a missing
// permission 403, a bad request 400, anything else is 500 with a fixed message,
// so internals never reach the client.
func Fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		Error(w, http.StatusNotFound, "not found")
		return
	case errors.Is(err, store.ErrForbidden):
		Error(w, http.StatusForbidden, "forbidden")
		return
	case errors.Is(err, store.ErrInvalid):
		Error(w, http.StatusBadRequest, "invalid request")
		return
	}
	slog.Error("web: request failed", "err", err)
	Error(w, http.StatusInternalServerError, "internal error")
}
