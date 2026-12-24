// Package uploadlink issues one-time upload links and serves POST /drop, with
// the token in the X-Upload-Token header, and POST /drop/{token}.
//
// The token is the only credential: the routes take no cookie and no bearer
// token. Tokens are random, stored only as a SHA-256 hash, and never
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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/web"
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
	// Stopping ends when the program is about to stop, cutting off what is still being sent; nil never does.
	Stopping context.Context

	running atomic.Int32 // uploads under way
}

// TokenHeader carries the token of a file sent to /drop.
const TokenHeader = "X-Upload-Token" //nolint:gosec // a header's name

// claimWait bounds the wait for the database's writer to take a link.
const claimWait = time.Minute

// answerWait bounds the reads for the answer to a finished upload.
const answerWait = 2 * time.Second

// endWait bounds each write after an upload, which still holds one of the few places.
const endWait = 2 * time.Minute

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

// tokenBytes is how many random bytes a token is made of.
const tokenBytes = 32

func hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Create issues a link for userID that works once until limits.UploadLinkTTL passes.
func (s *Service) Create(ctx context.Context, userID int64, o Options) (Link, error) {
	raw := make([]byte, tokenBytes)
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
		var live int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM upload_links WHERE user_id = ? AND `+liveLink,
			userID, now.Unix(), limits.UploadLinkTries).Scan(&live); err != nil {
			return err
		}
		if live >= limits.MaxLiveUploadLinks {
			return ErrTooManyLinks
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
	tries        int
}

var errNoLink = errors.New("uploadlink: no such link")

// liveLink holds for a link that can still be claimed; it takes the time and the tries a link has.
const liveLink = `used_at IS NULL AND expires_at > ? AND tries < ?`

// What a refused upload is told; each says what to do next.
const (
	deadLink  = "this upload link is unknown, used or expired; ask for a new link"
	tooLarge  = "file is too large"
	wrongKind = "only PDF, JPEG, PNG and HEIC files are accepted"
	slow      = "the upload took too long"
	failed    = "something went wrong"
	diskFull  = "Archive's disk is nearly full"
	noUpload  = "this link may not upload there; an administrator must give the account the Upload permission"
	lostColl  = "the link's collection no longer exists or is not yours; ask for a new link"

	stopping  = "Archive is stopping"
	brokenOff = "the file did not arrive whole"
	asForm    = "the file was sent as a form"

	sendSmaller = "send a smaller file to the same link"
	sendRight   = "send the right file to the same link"
	sendAsBody  = "send its bytes as the request body to the same link"
	sameLink    = "try the same link again"
	tryAgain    = failed + "; " + sameLink
)

// say adds what to do next; a spent link cannot be sent to again.
func say(problem, again string, spent bool) string {
	if again == "" {
		return problem
	}
	if spent {
		again = "ask for a new link"
	}
	return problem + "; " + again
}

// The reasons the security log gives for a refusal.
const (
	noLink       = "unknown, used or expired link"
	overSize     = "file too large"
	wrongType    = "not a PDF, JPEG, PNG or HEIC file"
	noRight      = "no upload right"
	noCollection = "collection gone or not theirs"
	noRoom       = "disk nearly full"
	tooSlow      = "upload took too long"
	accountGone  = "account off or gone"
	uploadFailed = "upload failed"
	busy         = "too many uploads at once"
	notChecked   = "link could not be checked"
	senderGone   = "the sender hung up"
	stoppedMid   = "Archive stopped during the upload"
)

// live tells, without taking the writer, whether token names a link that can be claimed.
func (s *Service) live(ctx context.Context, token string) (bool, error) {
	var one int
	err := s.DB.R.QueryRowContext(ctx, `SELECT 1 FROM upload_links WHERE token_hash = ? AND `+liveLink,
		hash(token), s.Now().Unix(), limits.UploadLinkTries).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// claimLink marks the link used and counts the try in one statement, so of
// several concurrent uses exactly one gets it.
func (s *Service) claimLink(ctx context.Context, token string) (c claim, err error) {
	now := s.Now().Unix()
	ctx, cancel := context.WithTimeout(ctx, claimWait)
	defer cancel()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var coll sql.NullInt64
		e := tx.QueryRowContext(ctx, `UPDATE upload_links SET used_at = ?, tries = tries + 1
			WHERE token_hash = ? AND `+liveLink+`
			RETURNING user_id, filename, collection_id, tries`, now, hash(token), now, limits.UploadLinkTries).Scan(&c.userID, &c.filename, &coll, &c.tries)
		c.collectionID = coll.Int64
		return e
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = errNoLink
	}
	return c, err
}

func (c claim) spent() bool { return c.tries >= limits.UploadLinkTries }

// held answers errNoLink once the link claimed as c has been removed.
func (s *Service) held(ctx context.Context, token string, c claim) error {
	var one int
	err := s.DB.R.QueryRowContext(ctx, `SELECT 1 FROM upload_links WHERE token_hash = ? AND used_at IS NOT NULL AND tries = ?`,
		hash(token), c.tries).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return errNoLink
	}
	return err
}

// release makes a claimed link usable again after a failed upload. ours gives
// the try back as well, where Archive is why it failed. It reports whether the
// link was freed.
func (s *Service) release(token string, ours bool) bool {
	back := 0
	if ours {
		back = 1
	}
	// Not the request's context, which may be cancelled already.
	ctx, cancel := context.WithTimeout(context.Background(), endWait)
	defer cancel()
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`UPDATE upload_links SET used_at = NULL, tries = tries - ? WHERE token_hash = ?`, back, hash(token))
		return e
	})
	if err != nil {
		slog.Error("upload link release failed", "err", err)
	}
	return err == nil
}

// Handler serves POST /drop and POST /drop/{token}. Mount it at both patterns.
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

// tokenFrom gives the request's token. A token in the header belongs to /drop
// alone, so that no request can name two links.
func tokenFrom(r *http.Request) (string, bool) {
	sent := r.Header.Values(TokenHeader)
	if token := r.PathValue("token"); token != "" {
		return token, len(sent) == 0
	}
	if len(sent) != 1 || len(sent[0]) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return "", false
	}
	_, err := base64.RawURLEncoding.DecodeString(sent[0])
	return sent[0], err == nil
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		fail(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	token, ok := tokenFrom(r)
	if !ok {
		s.dead(w, r)
		return
	}
	max := s.MaxBytes
	if max <= 0 {
		max = limits.MaxUploadBytes
	}

	live, err := s.live(r.Context(), token)
	if err != nil {
		slog.Error("upload link lookup failed", "err", err)
		s.logSampled(r, notChecked)
		fail(w, http.StatusInternalServerError, tryAgain)
		return
	}
	if !live {
		s.dead(w, r)
		return
	}
	defer s.running.Add(-1)
	if s.running.Add(1) > limits.MaxUploadsAtOnce {
		w.Header().Set("Retry-After", "10")
		s.logSampled(r, busy)
		fail(w, http.StatusServiceUnavailable, "too many uploads at once; try the same link again shortly")
		return
	}

	c, err := s.claimLink(r.Context(), token)
	if errors.Is(err, errNoLink) {
		s.dead(w, r)
		return
	}
	if err != nil {
		slog.Error("upload link claim failed", "err", err)
		s.logSampled(r, notChecked)
		fail(w, http.StatusInternalServerError, tryAgain)
		return
	}
	if r.ContentLength > max {
		freed := s.release(token, false)
		s.logRefused(r, c.userID, overSize)
		fail(w, http.StatusRequestEntityTooLarge, say(tooLarge, sendSmaller, c.spent() || !freed))
		return
	}
	readWithin(w, limits.UploadDeadline)
	if s.Stopping != nil {
		// After the line above, so that a stop already under way is not undone by it.
		unhook := context.AfterFunc(s.Stopping, func() { readWithin(w, 0) })
		defer unhook()
	}

	res, p, err := s.ingest(w, r, token, c, max)
	if err != nil && !s.stopped() {
		// The server reads on through what is left of the body before it answers.
		readWithin(w, limits.DropReadDeadline)
	}
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		// The creator can no longer upload: the link is dead, as if unknown.
		s.logRefused(r, c.userID, accountGone)
		fail(w, http.StatusNotFound, deadLink)
		return
	}
	if errors.Is(err, errNoLink) {
		s.logRefused(r, c.userID, noLink)
		fail(w, http.StatusNotFound, deadLink)
		return
	}
	if err != nil {
		status, problem, again, reason := refusal(err)
		// The file is stored, so the link stays used.
		stored := errors.Is(err, ingest.ErrNotRecorded)
		if reason == noRight && c.collectionID != 0 && p.Has(authz.Upload) {
			problem, reason = lostColl, noCollection
		}
		if reason == wrongType && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			problem, again, reason = asForm, sendAsBody, asForm
		}
		// Not a timeout or a hang-up: those are for the sender to cause, as often as it likes.
		ours := reason == noRoom || reason == uploadFailed || reason == stoppedMid
		// A refused file does not burn the link, so Claude can send the right one.
		held := !stored && !s.release(token, ours)
		if held && again == "" {
			again = sameLink
		}
		if reason == uploadFailed {
			slog.Error("upload link ingest failed", "err", err)
		}
		s.logRefused(r, c.userID, reason)
		fail(w, status, say(problem, again, stored || held || c.spent() && !ours))
		return
	}
	s.logUsed(r, c.userID, res)
	out := map[string]any{"document_id": res.DocumentID, "duplicate": res.Duplicate}
	// A stop or a sender gone cancels the request's context, and the file is in all the same.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), answerWait)
	defer cancel()
	if title, status, err := s.filed(ctx, p, res.DocumentID); err == nil {
		out["status"] = status
		// The sender of a copy need not know what the archive calls the original.
		if !res.Duplicate {
			out["title"] = title
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		// The file is in: a failed read must not turn that into an error.
		slog.Error("upload link answer failed", "err", err)
	}
	if s.PublicURL != nil {
		base, err := s.PublicURL(ctx)
		if err != nil {
			slog.Error("upload link answer: read public address", "err", err)
		} else if base != "" {
			out["url"] = strings.TrimRight(base, "/") + "/#/doc/" + strconv.FormatInt(res.DocumentID, 10)
		}
	}
	reply(w, http.StatusOK, out)
}

// readWithin gives the sender d from now to send what is read of the request.
func readWithin(w http.ResponseWriter, d time.Duration) {
	err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(d))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Warn("upload link: set read deadline", "err", err)
	}
}

// dead answers for a link that cannot be claimed.
func (s *Service) dead(w http.ResponseWriter, r *http.Request) {
	s.logSampled(r, noLink)
	fail(w, http.StatusNotFound, deadLink)
}

// The log writes outlive the request, and their failure never changes its answer.
// logSampled records a refusal anyone can cause.
func (s *Service) logSampled(r *http.Request, reason string) {
	if s.Log == nil {
		return
	}
	warnLog(s.Log.WriteSampled(r.Context(), seclog.UploadRefused, reason, web.ClientIP(r.Context()), nil), seclog.UploadRefused, nil)
}

func (s *Service) logRefused(r *http.Request, userID int64, reason string) {
	s.log(r, seclog.UploadRefused, userID, map[string]any{"reason": reason})
}

func (s *Service) logUsed(r *http.Request, userID int64, res ingest.Result) {
	s.log(r, seclog.UploadLinkUsed, userID, map[string]any{"document_id": res.DocumentID, "duplicate": res.Duplicate})
}

func (s *Service) log(r *http.Request, kind string, userID int64, detail map[string]any) {
	if s.Log == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), endWait)
	defer cancel()
	warnLog(s.Log.Write(ctx, kind, &userID, web.ClientIP(ctx), detail), kind, detail["document_id"])
}

// warnLog names the line that was dropped; documentID is nil where it is about none.
func warnLog(err error, kind string, documentID any) {
	if err != nil {
		slog.Error("upload link: write security log", "kind", kind, "document_id", documentID, "err", err)
	}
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

func (s *Service) ingest(w http.ResponseWriter, r *http.Request, token string, c claim, max int64) (ingest.Result, authz.Principal, error) {
	principal := func(ctx context.Context) (authz.Principal, error) {
		p, err := s.PrincipalFor(ctx, c.userID)
		p.ViaClaude = true
		return p, err
	}
	p, err := principal(r.Context())
	if err != nil {
		return ingest.Result{}, p, err
	}
	name := c.filename
	if name == "" {
		name = r.URL.Query().Get("filename")
	}
	if name == "" {
		name = "upload"
	}
	body := &sent{r: http.MaxBytesReader(w, r.Body, max)}
	// Kept here too, so that an account gone is known however the refusal comes back.
	var gone error
	res, err := s.Ingest.Ingest(r.Context(), p, ingest.Input{
		Reader:       body,
		Filename:     name,
		Source:       "claude",
		CollectionID: c.collectionID,
		Recheck: func(ctx context.Context) (authz.Principal, error) {
			now, err := principal(ctx)
			if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
				gone = err
			} else if err == nil {
				p = now
				err = s.held(ctx, token, c)
			}
			return now, err
		},
	})
	if gone != nil {
		err = errors.Join(gone, err)
	}
	// Once the file is stored it is past what the sender can break.
	if err != nil && !errors.Is(err, ingest.ErrNotRecorded) && !errors.Is(err, context.DeadlineExceeded) &&
		(body.err != nil || r.Context().Err() != nil) {
		cause := errHungUp
		if s.stopped() {
			cause = errStopped
		}
		err = fmt.Errorf("%w: %w", cause, err)
	}
	return res, p, err
}

var (
	errHungUp  = errors.New("uploadlink: the sender hung up")
	errStopped = errors.New("uploadlink: stopped during the upload")
)

func (s *Service) stopped() bool { return s.Stopping != nil && s.Stopping.Err() != nil }

// sent keeps a failure to read what was sent, to tell it from a failure to store it.
type sent struct {
	r   io.Reader
	err error
}

func (s *sent) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

// refusal gives what an upload that failed is answered, how to send it again
// where that can help, and why the log says it failed.
func refusal(err error) (status int, problem, again, reason string) {
	var tooBig *http.MaxBytesError
	switch {
	// First: the cut-off reaches the read as a deadline that has passed.
	case errors.Is(err, errStopped):
		return http.StatusServiceUnavailable, stopping, sameLink, stoppedMid
	case errors.Is(err, ingest.ErrTooLarge), errors.As(err, &tooBig):
		return http.StatusRequestEntityTooLarge, tooLarge, sendSmaller, overSize
	case errors.Is(err, ingest.ErrUnsupported):
		return http.StatusUnsupportedMediaType, wrongKind, sendRight, wrongType
	case errors.Is(err, ingest.ErrForbidden):
		return http.StatusForbidden, noUpload, "", noRight
	case errors.Is(err, ingest.ErrNoSpace):
		return http.StatusInsufficientStorage, diskFull, "", noRoom
	case errors.Is(err, os.ErrDeadlineExceeded):
		return http.StatusRequestTimeout, slow, sameLink, tooSlow
	case errors.Is(err, errHungUp):
		return http.StatusBadRequest, brokenOff, sameLink, senderGone
	default:
		return http.StatusInternalServerError, failed, sameLink, uploadFailed
	}
}
