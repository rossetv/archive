// Package uploadlink issues one-time upload links and serves POST /drop.
//
// A public link is made for one file, named by its size and SHA-256; a link for
// another app takes any file. Which of the two a request may use depends on the
// door it arrives at, never on what it says.
//
// The token in the X-Upload-Token header is the only credential: the route takes
// no cookie and no bearer token. Tokens are random, stored only as a SHA-256
// hash, and never logged.
package uploadlink

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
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
	// AppsDoorSet says links for other apps have a door of their own, so that Handler takes public links only.
	AppsDoorSet bool
	// PublicLinkBase is the address public links are made at, empty for PublicURL's /drop.
	PublicLinkBase string
	// Free gives the bytes the stored files' disk has left; nil never runs out.
	Free func() (uint64, error)

	mu       sync.Mutex
	underWay map[*upload]struct{}
}

// upload is one upload under way.
type upload struct {
	userID int64
	size   int64 // what it has to bring
	read   atomic.Int64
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

// Options are what is given with a new link.
type Options struct {
	// Filename names the document when the upload carries no name of its own.
	Filename string
	// CollectionID of 0 means the default collection.
	CollectionID int64
	// Size and SHA256 (lower-case hex) make a public link, which takes that
	// file alone. Give both or neither.
	Size   int64
	SHA256 string
}

// Link is a freshly issued link. Token is shown once and cannot be recovered.
type Link struct {
	Token     string
	ExpiresAt time.Time
	// ID names the link in the security log.
	ID string
}

// tokenBytes is how many random bytes a token is made of.
const tokenBytes = 32

func hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func linkID(token string) string { return hex.EncodeToString(hash(token))[:12] }

// Create issues a link for userID that stores one file, over which an upload may
// begin until its time passes.
func (s *Service) Create(ctx context.Context, userID int64, o Options) (Link, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return Link{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.Now()
	exp := now.Add(limits.UploadLinkTTL)
	var coll, size, sha any
	if o.CollectionID != 0 {
		coll = o.CollectionID
	}
	if o.SHA256 != "" {
		exp = now.Add(limits.PublicLinkTTL)
		size, sha = o.Size, o.SHA256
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
		_, err := tx.ExecContext(ctx, `INSERT INTO upload_links (token_hash, user_id, expires_at, created_at, filename, collection_id, size_bytes, sha256)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, hash(token), userID, exp.Unix(), now.Unix(), o.Filename, coll, size, sha)
		return err
	})
	if err != nil {
		return Link{}, err
	}
	return Link{Token: token, ExpiresAt: exp, ID: linkID(token)}, nil
}

// bound is what a link is for: a public link's file, or nothing.
type bound struct {
	userID int64
	size   int64
	sha    string
}

func (b bound) public() bool { return b.sha != "" }

type claim struct {
	bound
	filename     string
	collectionID int64
	tries        int
}

var errNoLink = errors.New("uploadlink: no such link")

// liveLink holds for a link that can still be claimed; it takes the time and the tries a link has.
const liveLink = `used_at IS NULL AND expires_at > ? AND tries < ?`

// What a refused upload is told; each says what to do next.
const (
	askAnew   = web.AskAnew
	deadLink  = web.DeadLink
	tooLarge  = "file is too large"
	wrongKind = "only PDF, JPEG, PNG and HEIC files are accepted"
	otherSize = "the file's size is not the one the link was made for"
	otherSum  = "this is not the file the link was made for"
	full      = "Archive has no room just now; wait and send to the same link"
	slow      = "the upload took too long"
	failed    = "something went wrong"
	diskFull  = "Archive's disk is nearly full"
	noUpload  = "this link may not upload there; an administrator must give the account the Upload permission"
	lostColl  = "the link's collection no longer exists or is not yours; " + askAnew

	stopping  = "Archive is stopping"
	brokenOff = "the file did not arrive whole"
	asForm    = "the file was sent as a form"

	sendSmaller = "send a smaller file to the same link"
	sendRight   = "send the right file to the same link"
	sendAsBody  = "send its bytes as the request body to the same link"
	sameLink    = "try the same link again"
	tryAgain    = failed + "; " + sameLink

	// A public link takes its own file only, so another file needs another link.
	newLink       = "ask create_upload_link for a new link with its size and SHA-256"
	publicSmaller = "make a smaller copy and " + newLink
	publicRight   = "send the file the link was made for to the same link, or for another file " + newLink
)

// say adds what to do next; a spent link cannot be sent to again.
func say(problem, again string, spent bool) string {
	if again == "" {
		return problem
	}
	if spent {
		again = askAnew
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
	wrongSize    = "wrong size"
	wrongFile    = "not the file the link was made for"
)

// outcomes names, for the security log, how the upload a reason is given for ended; any other failed.
var outcomes = map[string]string{
	overSize: "too large", wrongType: "wrong kind", asForm: "wrong kind", wrongSize: "wrong size", wrongFile: "wrong file",
	tooSlow: "too slow", senderGone: "broken off", busy: "busy", noRoom: "no room",
}

// live finds, without taking the writer, a link that can be claimed.
func (s *Service) live(ctx context.Context, token string) (b bound, ok bool, err error) {
	var size sql.NullInt64
	var sha sql.NullString
	err = s.DB.R.QueryRowContext(ctx, `SELECT user_id, size_bytes, sha256 FROM upload_links WHERE token_hash = ? AND `+liveLink,
		hash(token), s.Now().Unix(), limits.UploadLinkTries).Scan(&b.userID, &size, &sha)
	if errors.Is(err, sql.ErrNoRows) {
		return b, false, nil
	}
	b.size, b.sha = size.Int64, sha.String
	return b, err == nil, err
}

// place takes one of the places uploads run in, or says why there is none. max
// is the largest file, which storing any one of them needs room for.
func (s *Service) place(u *upload, max int64) (refused string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mine, coming := 0, int64(0)
	for o := range s.underWay {
		if o.userID == u.userID {
			mine++
		}
		coming += o.size - min(o.read.Load(), o.size)
	}
	if len(s.underWay) >= limits.MaxUploadsAtOnce || mine >= limits.MaxUploadsPerPerson {
		return busy
	}
	if s.Free != nil {
		// Free space that cannot be read does not stop an upload.
		if free, err := s.Free(); err == nil && free < uint64(coming+limits.MinFreeDiskBytes+max) { //nolint:gosec // all are positive
			return noRoom
		}
	}
	if s.underWay == nil {
		s.underWay = map[*upload]struct{}{}
	}
	s.underWay[u] = struct{}{}
	return ""
}

func (s *Service) leave(u *upload) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.underWay, u)
}

// claimLink marks the link used and counts the try in one statement, so of
// several concurrent uses exactly one gets it.
func (s *Service) claimLink(ctx context.Context, token string) (c claim, err error) {
	now := s.Now().Unix()
	ctx, cancel := context.WithTimeout(ctx, claimWait)
	defer cancel()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var coll, size sql.NullInt64
		var sha sql.NullString
		e := tx.QueryRowContext(ctx, `UPDATE upload_links SET used_at = ?, tries = tries + 1
			WHERE token_hash = ? AND `+liveLink+`
			RETURNING user_id, filename, collection_id, tries, size_bytes, sha256`, now, hash(token), now, limits.UploadLinkTries).
			Scan(&c.userID, &c.filename, &coll, &c.tries, &size, &sha)
		c.collectionID, c.size, c.sha = coll.Int64, size.Int64, sha.String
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

// Handler serves POST /drop on the main port. Mount it at that pattern.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serve(w, r, func(public bool) bool { return public || !s.AppsDoorSet })
	})
}

// Door serves POST /drop, and nothing else, at a door of one kind of link's
// own: the public door, or the one for other apps.
func (s *Service) Door(public bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/drop" {
			fail(w, http.StatusNotFound, deadLink)
			return
		}
		s.serve(w, r, func(kind bool) bool { return kind == public })
	})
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

// tokenFrom gives the request's token, if it has exactly one of a token's form.
func tokenFrom(r *http.Request) (string, bool) {
	sent := r.Header.Values(TokenHeader)
	if len(sent) != 1 || len(sent[0]) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return "", false
	}
	_, err := base64.RawURLEncoding.DecodeString(sent[0])
	return sent[0], err == nil
}

// serve takes a file over a link of a kind that takes allows.
func (s *Service) serve(w http.ResponseWriter, r *http.Request, takes func(public bool) bool) {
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

	b, live, err := s.live(r.Context(), token)
	if err != nil {
		slog.Error("upload link lookup failed", "err", err)
		s.logSampled(r, notChecked)
		fail(w, http.StatusInternalServerError, tryAgain)
		return
	}
	if !live || !takes(b.public()) {
		s.dead(w, r)
		return
	}
	// What the sender says it sends, and the most it may send where it says nothing that can be.
	size := r.ContentLength
	if b.public() {
		size = b.size
	} else if size < 0 || size > max {
		size = max
	}
	u := &upload{userID: b.userID, size: size}
	l := line{link: linkID(token), public: b.public(), bytes: r.ContentLength, read: &u.read}
	switch s.place(u, max) {
	case busy:
		w.Header().Set("Retry-After", "10")
		s.logRefused(r, b.userID, l, busy)
		fail(w, http.StatusServiceUnavailable, "too many uploads at once; try the same link again shortly")
		return
	case noRoom:
		w.Header().Set("Retry-After", "30")
		s.logRefused(r, b.userID, l, noRoom)
		fail(w, http.StatusServiceUnavailable, full)
		return
	}
	defer s.leave(u)

	c, err := s.claimLink(r.Context(), token)
	if errors.Is(err, errNoLink) {
		s.dead(w, r)
		return
	}
	if err != nil {
		slog.Error("upload link claim failed", "err", err)
		s.logRefused(r, b.userID, l, notChecked)
		fail(w, http.StatusInternalServerError, tryAgain)
		return
	}
	// Before the body is read.
	status, problem, again, reason := 0, "", "", ""
	switch {
	case c.public() && r.ContentLength != c.size:
		status, problem, again, reason = http.StatusUnprocessableEntity, otherSize, publicRight, wrongSize
	case r.ContentLength > max:
		status, problem, again, reason = http.StatusRequestEntityTooLarge, tooLarge, sendSmaller, overSize
	}
	if status != 0 {
		freed := s.release(token, false)
		s.logRefused(r, c.userID, l, reason)
		fail(w, status, say(problem, again, c.spent() || !freed))
		return
	}
	within := limits.UploadGrace + time.Duration(size)*time.Second/limits.UploadBytesPerSecond
	readWithin(w, within)
	if s.Stopping != nil {
		// After the line above, so that a stop already under way is not undone by it.
		unhook := context.AfterFunc(s.Stopping, func() { readWithin(w, 0) })
		defer unhook()
	}

	res, p, err := s.ingest(w, r, token, c, u, max)
	if err != nil && !s.stopped() {
		// The server reads on through what is left of the body before it answers.
		readWithin(w, limits.DropReadDeadline)
	}
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		// The creator can no longer upload: the link is dead, as if unknown.
		s.logRefused(r, c.userID, l, accountGone)
		fail(w, http.StatusNotFound, deadLink)
		return
	}
	if errors.Is(err, errNoLink) {
		s.logRefused(r, c.userID, l, noLink)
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
		if c.public() {
			switch again {
			case sendSmaller:
				again = publicSmaller
			case sendRight:
				again = publicRight
			}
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
		s.logRefused(r, c.userID, l, reason)
		fail(w, status, say(problem, again, stored || held || c.spent() && !ours))
		return
	}
	s.logUsed(r, c.userID, l, res)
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

// line is what the security log says of an upload over a live link.
type line struct {
	link   string
	public bool
	bytes  int64 // as the sender declared, -1 where it did not
	read   *atomic.Int64
}

func (s *Service) logRefused(r *http.Request, userID int64, l line, reason string) {
	outcome, ok := outcomes[reason]
	if !ok {
		outcome = "failed"
	}
	s.log(r, seclog.UploadRefused, userID, l, outcome, map[string]any{"reason": reason})
}

func (s *Service) logUsed(r *http.Request, userID int64, l line, res ingest.Result) {
	s.log(r, seclog.UploadLinkUsed, userID, l, "stored", map[string]any{"document_id": res.DocumentID, "duplicate": res.Duplicate})
}

// Kind names a link's kind in the security log.
func Kind(public bool) string {
	if public {
		return "public"
	}
	return "app"
}

func (s *Service) log(r *http.Request, kind string, userID int64, l line, outcome string, detail map[string]any) {
	bytes := l.bytes
	if bytes < 0 {
		bytes = l.read.Load()
	}
	detail["link"], detail["kind"], detail["bytes"], detail["outcome"] = l.link, Kind(l.public), bytes, outcome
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
	err = s.DB.R.QueryRowContext(ctx, `SELECT d.title, CASE WHEN `+query.Held("d")+` THEN 'processing' WHEN d.status = 'needs_look' THEN 'needs' ELSE d.status END
		FROM documents d WHERE d.id = ? AND `+vis, append([]any{id}, args...)...).Scan(&title, &status)
	return title, status, err
}

func (s *Service) ingest(w http.ResponseWriter, r *http.Request, token string, c claim, u *upload, max int64) (ingest.Result, authz.Principal, error) {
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
	body := &sent{r: http.MaxBytesReader(w, r.Body, max), n: &u.read}
	// Kept here too, so that an account gone is known however the refusal comes back.
	var gone error
	res, err := s.Ingest.Ingest(r.Context(), p, ingest.Input{
		Reader:       body,
		Filename:     name,
		Source:       "claude",
		CollectionID: c.collectionID,
		Size:         c.size,
		SHA256:       c.sha,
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
	n   *atomic.Int64 // bytes read
	err error
}

func (s *sent) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	s.n.Add(int64(n))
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
	case errors.Is(err, ingest.ErrOtherFile):
		return http.StatusUnprocessableEntity, otherSum, sendRight, wrongFile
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
