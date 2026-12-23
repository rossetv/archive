// Package uploadlink issues one-time upload links and serves POST /drop/{token}.
//
// The token in the URL is the only credential: the route takes no cookie and
// no bearer token. Tokens are random, stored only as a SHA-256 hash, and never
// logged.
package uploadlink

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
)

// Service issues links and serves the drop route.
type Service struct {
	DB     *db.DB
	Ingest *ingest.Service
	// PrincipalFor builds the acting principal of the link's creator, as
	// auth.Service.PrincipalFor does.
	PrincipalFor func(ctx context.Context, userID int64) (authz.Principal, error)
	Now          func() time.Time
	// PublicURL is Archive's address as people reach it, empty while unset.
	PublicURL func(ctx context.Context) (string, error)
	// MaxBytes caps one upload; zero means limits.MaxUploadBytes.
	MaxBytes int64
	// Log is the security log; nil records nothing.
	Log *seclog.Log
}

// ErrTooManyLinks means the person already has as many live links as one may have.
var ErrTooManyLinks = errors.New("uploadlink: too many live upload links")

// Options are the optional hints given with a new link.
type Options struct {
	// Filename names the document when the upload carries no name of its own.
	Filename string
	// CollectionID of 0 means the default collection.
	CollectionID int64
}

// Link is a freshly issued link. Token is shown once and cannot be recovered.
type Link struct {
	Token     string
	ExpiresAt time.Time
}

func hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Create issues a link for userID that works once until limits.UploadLinkTTL passes.
func (s *Service) Create(ctx context.Context, userID int64, o Options) (Link, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Link{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.Now()
	exp := now.Add(limits.UploadLinkTTL)
	var coll any
	if o.CollectionID != 0 {
		coll = o.CollectionID
	}
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		// Used links expire within the TTL too, so one cutoff clears both.
		if _, err := tx.ExecContext(ctx, `DELETE FROM upload_links WHERE expires_at < ?`, now.Add(-24*time.Hour).Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO upload_links (token_hash, user_id, expires_at, created_at, filename, collection_id)
			VALUES (?, ?, ?, ?, ?, ?)`, hash(token), userID, exp.Unix(), now.Unix(), o.Filename, coll)
		return err
	})
	if err != nil {
		return Link{}, err
	}
	return Link{Token: token, ExpiresAt: exp}, nil
}

type claim struct {
	userID       int64
	filename     string
	collectionID int64
}

var errNoLink = errors.New("uploadlink: no such link")

// What a refused upload is told; each says what to do next.
const (
	deadLink = "this upload link is unknown, used or expired; ask for a new link"
	tooLarge = "file is too large; send a smaller file to the same link"
	tryAgain = "something went wrong; try the same link again"
)

// claimLink marks the link used in one statement, so of several concurrent
// uses exactly one gets it.
func (s *Service) claimLink(ctx context.Context, token string) (c claim, err error) {
	now := s.Now().Unix()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var coll sql.NullInt64
		e := tx.QueryRowContext(ctx, `UPDATE upload_links SET used_at = ?
			WHERE token_hash = ? AND used_at IS NULL AND expires_at > ?
			RETURNING user_id, filename, collection_id`, now, hash(token), now).Scan(&c.userID, &c.filename, &coll)
		c.collectionID = coll.Int64
		return e
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = errNoLink
	}
	return c, err
}

// release makes a claimed link usable again after a failed upload.
func (s *Service) release(token string) {
	// The request context may be cancelled already.
	err := s.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`UPDATE upload_links SET used_at = NULL WHERE token_hash = ?`, hash(token))
		return e
	})
	if err != nil {
		slog.Error("upload link release failed", "err", err)
	}
}

// Handler serves POST /drop/{token}. Mount it at that pattern.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		fail(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	token := r.PathValue("token")
	if token == "" {
		token = strings.TrimPrefix(r.URL.Path, "/drop/")
	}
	max := s.MaxBytes
	if max <= 0 {
		max = limits.MaxUploadBytes
	}
	if r.ContentLength > max {
		fail(w, http.StatusRequestEntityTooLarge, tooLarge)
		return
	}

	c, err := s.claimLink(r.Context(), token)
	if errors.Is(err, errNoLink) {
		fail(w, http.StatusNotFound, deadLink)
		return
	}
	if err != nil {
		slog.Error("upload link claim failed", "err", err)
		fail(w, http.StatusInternalServerError, tryAgain)
		return
	}

	res, p, err := s.ingest(r, c, max)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		// The creator can no longer upload: the link is dead, as if unknown.
		fail(w, http.StatusNotFound, deadLink)
		return
	}
	if err != nil {
		// A refused file does not burn the link, so Claude can send the right one.
		s.release(token)
		s.failIngest(w, err)
		return
	}
	out := map[string]any{"document_id": res.DocumentID, "duplicate": res.Duplicate}
	if title, status, err := s.filed(r.Context(), p, res.DocumentID); err == nil {
		out["title"], out["status"] = title, status
	} else if !errors.Is(err, sql.ErrNoRows) {
		// The file is in: a failed read must not turn that into an error.
		slog.Error("upload link answer failed", "err", err)
	}
	if s.PublicURL != nil {
		base, err := s.PublicURL(r.Context())
		if err != nil {
			slog.Error("upload link answer: read public address", "err", err)
		} else if base != "" {
			out["url"] = strings.TrimRight(base, "/") + "/#/doc/" + strconv.FormatInt(res.DocumentID, 10)
		}
	}
	reply(w, http.StatusOK, out)
}

// filed reads the title and status of a document p may see, with the status
// named as the API names it.
func (s *Service) filed(ctx context.Context, p authz.Principal, id int64) (title, status string, err error) {
	if !p.Has(authz.View) {
		return "", "", sql.ErrNoRows
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	//nolint:gosec // vis is built by authz.Visible
	err = s.DB.R.QueryRowContext(ctx, `SELECT d.title, CASE d.status WHEN 'needs_look' THEN 'needs' ELSE d.status END
		FROM documents d WHERE d.id = ? AND `+vis, append([]any{id}, args...)...).Scan(&title, &status)
	return title, status, err
}

func (s *Service) ingest(r *http.Request, c claim, max int64) (ingest.Result, authz.Principal, error) {
	p, err := s.PrincipalFor(r.Context(), c.userID)
	if err != nil {
		return ingest.Result{}, p, err
	}
	p.ViaClaude = true
	name := c.filename
	if name == "" {
		name = r.URL.Query().Get("filename")
	}
	if name == "" {
		name = "upload"
	}
	res, err := s.Ingest.Ingest(r.Context(), p, ingest.Input{
		Reader:       http.MaxBytesReader(nil, r.Body, max),
		Filename:     name,
		Source:       "claude",
		CollectionID: c.collectionID,
	})
	return res, p, err
}

func (s *Service) failIngest(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, ingest.ErrTooLarge), errors.As(err, &tooBig):
		fail(w, http.StatusRequestEntityTooLarge, tooLarge)
	case errors.Is(err, ingest.ErrUnsupported):
		fail(w, http.StatusUnsupportedMediaType, "only PDF, JPEG, PNG and HEIC files are accepted; send the right file to the same link")
	case errors.Is(err, ingest.ErrForbidden):
		fail(w, http.StatusForbidden, "this link may not upload there; an administrator must give the account the Upload permission")
	default:
		slog.Error("upload link ingest failed", "err", err)
		fail(w, http.StatusInternalServerError, tryAgain)
	}
}
