// Package mail reads one inbox, an IMAP mailbox or a bucket Amazon SES saves
// mail to, and files the attachments of accepted messages as documents.
// Messages from senders that fail the checks are held for an admin.
//
// Each message goes pending, then its work is done (its outcome is recorded),
// then it is put away (moved to the processed folder, or deleted from the
// bucket), then done. A crash at any point resumes the message; document ingest
// keys make a repeat harmless. One met by a crash maxTries times is put away unopened.
package mail

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/ses"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/tunnel"
)

const (
	// pollTimeout bounds one poll; a backlog left over is taken by the next, at once.
	pollTimeout = 10 * time.Minute
	// testTimeout bounds a connection test.
	testTimeout = 30 * time.Second
	// dialTimeout bounds opening the connection to the server.
	dialTimeout = 30 * time.Second
	// giveUpAfter is how long a message may keep failing before it is held.
	giveUpAfter = 24 * time.Hour
	// maxLostChecks is how many checks in a row may lose the connection with
	// nothing read before the next one waits for its interval.
	maxLostChecks = 3
	// maxBackoff caps the wait between attempts on a failing message.
	maxBackoff = time.Hour
	// maxTries is how many tries at a message may end with the program itself. The
	// first may be chance, such as a power cut.
	maxTries = 2
)

// Service polls the inbox. All fields except Health and SecLog are required.
type Service struct {
	DB       *db.DB
	Files    *files.Store
	Ingest   *ingest.Service
	Secrets  *secrets.Store
	Settings *settings.Store
	// Auth gives the principal mail is filed as: the sender's own permissions
	// and collections.
	Auth   *auth.Service
	Health *health.Registry
	SecLog *seclog.Log
	Now    func() time.Time
	// Heavy, when set, is taken while held mail is filed.
	Heavy imaging.Heavy

	// limit bounds one poll in place of pollTimeout, when set.
	limit func(context.Context) (context.Context, context.CancelFunc)
	// proxy stands in for http.ProxyFromEnvironment and roots for the system's certificates, when set.
	proxy func(*http.Request) (*url.URL, error)
	roots *x509.CertPool
	// sesBase replaces Amazon's address, when set.
	sesBase string
	// stored wraps a stored message as it is read, when set.
	stored func(io.Reader) io.Reader

	mu sync.Mutex // one poll at a time
	// lost counts the checks in a row that lost the connection with nothing read.
	lost    int
	wake    chan struct{}
	stateMu sync.Mutex
	checked time.Time
	lastErr string
	// checkedSES is the kind of inbox checked and lastErr are about.
	checkedSES bool
	// progress says how far a backlog has got, while one is being read.
	progress string
	// filing holds the held messages being filed now.
	filingMu sync.Mutex
	filing   map[int64]bool
	// sums holds what attachmentSums has read.
	sums sync.Map
	// triesOver holds the keys of tries that ended, until their count is cleared.
	triesOver sync.Map
	// verdicts is what the stored header of each listed held message says of why it is held, by the
	// kind of inbox, the sender check's settings and content.
	verdictMu sync.Mutex
	verdicts  map[string]string
	// Checks are numbered as they begin: begun is the latest, done the latest
	// finished, and came the messages that one handled.
	begun, done, came int
}

// Status is the inbox's state shown in settings. State is "ok", "error" or
// "unconfigured".
type Status struct {
	State     string
	Message   string
	CheckedAt time.Time
	// Fault is what is wrong with the mailbox itself; unlike Message it counts no mail.
	Fault         string
	MessagesToday int
	// ChecksBegun and ChecksDone number the latest check to begin and to finish;
	// Read counts the messages the finished one handled.
	ChecksBegun, ChecksDone, Read int
	// Failing counts messages still being retried after an error.
	Failing int
	// RecentSkipped lists mail left unfiled in the last week, losses first;
	// SkippedMore counts what it leaves out.
	RecentSkipped []Skipped
	SkippedMore   int
}

// Trigger asks Run to poll now instead of waiting out the interval.
func (s *Service) Trigger() {
	select {
	case s.wakeCh() <- struct{}{}:
	default:
	}
}

func (s *Service) wakeCh() chan struct{} {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

// Run polls until ctx ends, every interval from the settings.
func (s *Service) Run(ctx context.Context) {
	for {
		if err := s.Poll(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("mail poll failed", "err", err)
		}
		wait := 10 * time.Minute
		if cfg, err := s.Settings.Mail(ctx); err == nil && cfg.IntervalMinutes >= 1 {
			wait = time.Duration(cfg.IntervalMinutes) * time.Minute
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.wakeCh():
		case <-t.C:
		}
		t.Stop()
	}
}

// record keeps what a check of cfg's inbox came to.
func (s *Service) record(cfg settings.Mail, err error) {
	s.stateMu.Lock()
	s.checked, s.checkedSES = s.Now(), cfg.IsSES()
	s.lastErr, s.progress = "", ""
	if err != nil {
		s.lastErr = friendly(cfg, err)
	}
	s.stateMu.Unlock()
	if s.Health != nil {
		var pe *tunnel.Error
		// The Claude connector reads the detail and may not see an Amazon inbox's
		// settings, which the URL in a raw error holds.
		detail := ""
		if err != nil && !cfg.IsSES() {
			detail = err.Error()
		}
		switch {
		case err == nil:
			s.Health.Set(health.Mail, true, "checked")
		case errors.As(err, &pe):
			s.Health.SetFailed(health.Mail, health.FaultProxy, pe.Msg, detail)
		case cfg.IsSES():
			// Every other fault's sentence speaks of a mailbox.
			s.Health.SetFailed(health.Mail, health.FaultAmazon, friendly(cfg, err), detail)
		case errors.Is(err, secrets.ErrNeedsReentry), errors.Is(err, secrets.ErrHostMismatch):
			s.Health.SetFailed(health.Mail, health.FaultPassword, friendly(cfg, err), detail)
		default:
			s.Health.Set(health.Mail, false, detail)
		}
	}
}

// Status reports the inbox's state and today's message count.
func (s *Service) Status(ctx context.Context) (Status, error) {
	cfg, err := s.Settings.Mail(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{State: "ok"}
	s.stateMu.Lock()
	st.CheckedAt, st.Message = s.checked, s.lastErr
	progress := s.progress
	st.ChecksBegun, st.ChecksDone, st.Read = s.begun, s.done, s.came
	// What was found about the other kind of inbox says nothing of this one.
	if s.checkedSES != cfg.IsSES() {
		st.CheckedAt, st.Message, progress = time.Time{}, "", ""
	}
	s.stateMu.Unlock()
	st.Fault = st.Message
	switch {
	case !cfg.SetUp():
		st.State = "unconfigured"
	case st.Message != "":
		st.State = "error"
	case st.CheckedAt.IsZero():
		// "ok" is said only after a check has gone through.
		st.State, st.Message = "unconfigured", "Not checked yet."
	default:
		st.Message = progress
	}
	if st.Failing, err = s.failing(ctx, mailboxKey(cfg)); err != nil {
		return st, err
	}
	if st.Failing > 0 && st.State == "ok" {
		st.State = "error"
		st.Message = retryingMessage(st.Failing)
	}
	day := s.Now().UTC().Truncate(24 * time.Hour).Unix()
	// Mail for another address is left alone, so it was not read.
	if err = s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM mail_seen WHERE at >= ? AND outcome NOT LIKE 'skipped: not addressed%'`, day).Scan(&st.MessagesToday); err != nil {
		return st, err
	}
	if st.RecentSkipped, err = s.RecentSkipped(ctx); err != nil {
		return st, err
	}
	st.SkippedMore, err = s.skippedMore(ctx)
	return st, err
}

func retryingMessage(n int) string {
	if n == 1 {
		return "1 email couldn't be filed and will be tried again"
	}
	return fmt.Sprintf("%d emails couldn't be filed and will be tried again", n)
}

// filingError is a poll that connected fine but could not file some messages;
// it is not a fault of the connection to the inbox.
type filingError struct{ error }

func (e filingError) Unwrap() error { return e.error }

func (s *Service) failing(ctx context.Context, box string) (n int, err error) {
	err = s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM mail_seen WHERE mailbox = ? AND state = 'pending' AND attempts > 0`, box).Scan(&n)
	return n, err
}

// dial opens a client that the end of ctx closes, from before the server's first
// word: a server that goes silent cannot hold the caller. stop releases that.
func (s *Service) dial(ctx context.Context, security, addr string) (c *imapclient.Client, stop func() bool, err error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, nil, err
	}
	// dialTimeout covers the TCP connection, the proxy's answer and an implicit TLS handshake.
	opening, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var conn net.Conn
	var proxied bool
	if security != "none" && security != "starttls" {
		conn, err = s.dialer().DialTLS(opening, addr, "imap")
	} else {
		conn, proxied, err = s.dialer().Open(opening, addr, security == "none")
	}
	if err != nil {
		return nil, nil, err
	}
	stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	if security != "starttls" {
		return imapclient.New(conn, nil), stop, nil
	}
	c, err = imapclient.NewStartTLS(conn, &imapclient.Options{TLSConfig: &tls.Config{ServerName: host, RootCAs: s.roots}})
	if err != nil {
		stop()
		if proxied {
			// The client closes its own end once it hears of the cut, and may tell only of that.
			if errors.Is(err, net.ErrClosed) && ctx.Err() == nil {
				err = io.ErrUnexpectedEOF
			}
			err = tunnel.Cut(err, fmt.Sprintf("The proxy at HTTPS_PROXY closed the connection during STARTTLS. It may only allow port 993: use port 993 with TLS, or allow %s in the proxy.", addr))
		}
		return nil, nil, err
	}
	return c, stop, nil
}

func (s *Service) dialer() *tunnel.Dialer {
	return &tunnel.Dialer{Proxy: s.proxy, Roots: s.roots}
}

// connect opens the saved inbox: for a mailbox it dials, logs in and selects the
// read folder, and for a bucket it asks Amazon nothing yet. The caller closes the
// inbox it returns.
func (s *Service) connect(ctx context.Context) (in *inbox, cfg settings.Mail, err error) {
	cfg, err = s.Settings.Mail(ctx)
	if err != nil {
		return nil, cfg, err
	}
	if !cfg.SetUp() || len(cfg.AcceptAddresses) == 0 {
		return nil, cfg, errNotConfigured
	}
	name, host := cfg.Secret()
	pw, err := s.Secrets.Use(ctx, name, host)
	if err != nil {
		return nil, cfg, fmt.Errorf("%s: %w", name, err)
	}
	if cfg.IsSES() {
		return s.sesInbox(cfg, pw), cfg, nil
	}
	if cfg.Security == "" {
		cfg.Security = "tls"
	}
	addr, err := mailAddr(cfg)
	if err != nil {
		return nil, cfg, err
	}
	c, stopHook, err := s.dial(ctx, cfg.Security, addr)
	if err != nil {
		return nil, cfg, &stepError{"connect", err}
	}
	closeAll := func() { stopHook(); _ = c.Close() }
	if err := c.Login(cfg.Username, pw).Wait(); err != nil {
		closeAll()
		return nil, cfg, &stepError{"login", err}
	}
	folder := readFolder(cfg)
	sel, err := c.Select(folder, nil).Wait()
	if err != nil {
		closeAll()
		return nil, cfg, &stepError{"select " + strconv.Quote(folder), err}
	}
	return imapInbox(c, cfg, sel.UIDValidity, stopHook), cfg, nil
}

// mailAddr is where cfg's server is dialled.
func mailAddr(cfg settings.Mail) (string, error) {
	if _, _, err := net.SplitHostPort(cfg.Host); err == nil {
		return "", errPortInServer
	}
	return net.JoinHostPort(cfg.Host, strconv.Itoa(mailPort(cfg))), nil
}

func mailPort(cfg settings.Mail) int {
	switch {
	case cfg.Port != 0:
		return cfg.Port
	case cfg.Security == "starttls" || cfg.Security == "none":
		return 143
	}
	return 993
}

var (
	errNotConfigured = errors.New("enter the server and the address to accept mail for")
	errPortInServer  = errors.New("the server name holds a port")
)

// stepError names the step of connecting that failed.
type stepError struct {
	step string
	err  error
}

func (e *stepError) Error() string { return e.step + ": " + e.err.Error() }
func (e *stepError) Unwrap() error { return e.err }

// testError carries the sentence shown to an admin, with the cause behind it.
type testError struct {
	msg   string
	cause error
}

func (e *testError) Error() string { return e.msg }
func (e *testError) Unwrap() error { return e.cause }

// friendly turns a connection error on cfg's inbox into a sentence for the
// settings page.
func friendly(cfg settings.Mail, err error) string {
	var se *stepError
	var pe *tunnel.Error
	switch {
	case errors.As(err, &pe):
		return pe.Msg
	case cfg.IsSES():
		return sesFriendly(cfg, err)
	case errors.Is(err, errNotConfigured):
		return "Enter the server and the address to accept mail for, then save."
	case errors.Is(err, secrets.ErrNeedsReentry), errors.Is(err, secrets.ErrHostMismatch):
		return "Enter the mail password again."
	case errors.Is(err, errPortInServer):
		return "The server field holds a port. Enter the server name alone there, and the port in the port field."
	case errors.As(err, &se) && se.step == "connect":
		return "Could not reach the mail server. Check the server, port and security setting."
	case errors.As(err, &se) && !errors.As(err, new(*imap.Error)):
		return "The connection closed before the mail server answered. Try again."
	case errors.As(err, &se) && se.step == "login":
		return "The mailbox refused the login. Check the username and password."
	case errors.As(err, &se):
		return "The mail folder could not be opened. Check the folder name."
	}
	return "The mailbox could not be checked. Try again."
}

// Test checks that the saved inbox can be reached: the read folder of a mailbox
// opened, or one object of a bucket listed. A failure comes back as a short
// sentence; the cause is behind it. Either way it counts as a check of the inbox.
func (s *Service) Test(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	in, cfg, err := s.connect(ctx)
	if err == nil {
		if bucket, ok := in.source.(*sesSource); ok {
			err = bucket.client.Reach(ctx)
			_ = in.close()
		} else {
			in.logout()
			err = in.close()
		}
	}
	if cfg.SetUp() {
		s.record(cfg, err)
	}
	if err != nil {
		// Run logs what a poll meets; this is the only place for what Check now meets.
		slog.Warn("mail check failed", "err", err)
		return &testError{friendly(cfg, err), err}
	}
	return nil
}

// Poll fetches the new messages once. A panic ends this check, not the program.
func (s *Service) Poll(ctx context.Context) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateMu.Lock()
	s.begun++
	check := s.begun
	s.stateMu.Unlock()
	// read and total count the messages the search returned; fresh, those this poll handled.
	var read, total, fresh int
	var cfg settings.Mail
	// Deferred first so that it runs last, over what the others recorded on the way out.
	defer func() {
		// The check is over only once what it found has been recorded.
		defer func() {
			s.stateMu.Lock()
			s.done, s.came = check, fresh
			s.stateMu.Unlock()
		}()
		if v := recover(); v != nil {
			logPanic("mail check caused a panic", v)
			err = errPanic
			s.record(cfg, err)
		}
	}()
	parent := ctx
	limit := s.limit
	if limit == nil {
		limit = func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, pollTimeout)
		}
	}
	ctx, cancel := limit(ctx)
	defer cancel()
	in, cfg, err := s.connect(ctx)
	if errors.Is(err, errNotConfigured) {
		if cfg.SetUp() {
			s.record(cfg, err)
		} else if s.Health != nil {
			// Whatever was last found wrong was found with other settings.
			s.Health.Forget(health.Mail)
		}
		return nil
	}
	if err != nil {
		s.record(cfg, err)
		return err
	}
	defer func() { _ = in.close() }()
	defer func() {
		// The poll's own time running out, with mail getting through, is a backlog and no fault.
		if fresh > 0 && ctx.Err() != nil && parent.Err() == nil {
			s.record(cfg, nil)
			s.stateMu.Lock()
			s.progress = fmt.Sprintf("%d of %d read", read, total)
			s.stateMu.Unlock()
			s.Trigger()
			err = nil
			return
		}
		if errors.As(err, new(filingError)) {
			s.record(cfg, nil)
			return
		}
		s.record(cfg, err)
	}()

	box, uv := in.box, in.uv
	if err := s.PruneHeld(ctx); err != nil {
		return err
	}
	if err := s.pruneSkipped(ctx); err != nil {
		return err
	}
	uids, err := in.list(ctx)
	if err != nil {
		return err
	}
	if err := s.pruneGone(ctx, in, uids); err != nil {
		return err
	}
	// Mail left for its address is looked at again once the addresses are others.
	if _, err := s.DB.W.ExecContext(ctx, `DELETE FROM mail_seen WHERE mailbox = ? AND outcome LIKE 'skipped: not addressed%' AND outcome <> ?`,
		box, notAddressed(cfg.AcceptAddresses)); err != nil {
		return err
	}
	if err := s.leastFailedFirst(ctx, box, uv, uids); err != nil {
		return err
	}
	total = len(uids)
	var failed []error
	for i, uid := range uids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.backingOff(ctx, box, uv, uid) {
			continue
		}
		state, outcome, err := s.seen(ctx, box, uv, uid)
		if err != nil {
			return err
		}
		if state == "done" {
			read++
			continue
		}
		handle := func() error { return s.handle(ctx, in, uid) }
		end := func() {}
		// With an outcome recorded the message is not opened again.
		if outcome == "" {
			var tries int
			if tries, end, err = s.begin(parent, messageRef(box, uv, uid)); err != nil {
				return err
			}
			if tries > maxTries {
				handle = func() error { return s.putAway(ctx, in, uid) }
			}
		}
		herr := guard(uid, handle)
		if errors.Is(herr, errPanic) {
			if herr = s.setAside(ctx, box, uv, uid, message.Header{}, unreadable); herr == nil {
				herr = guard(uid, handle)
			}
		}
		if herr == nil {
			end()
			read++
			fresh++
			continue
		}
		expired := ctx.Err() != nil
		if expired || !in.alive(ctx) {
			end()
			// A message no check gets past must back off, or nothing behind it is read.
			// Time running out after other mail got through is only a backlog.
			if parent.Err() == nil && (!expired || fresh == 0) {
				s.attempt(context.WithoutCancel(ctx), box, uv, uid, herr)
				if fresh > 0 {
					s.lost = 0
				} else {
					s.lost++
				}
				// A server that drops every fetch must not be logged in to over and over.
				if i < len(uids)-1 && s.lost < maxLostChecks {
					s.Trigger()
				}
			}
			return fmt.Errorf("message %d: %w", uid, herr)
		}
		failed = append(failed, fmt.Errorf("message %d: %w", uid, herr))
		// Holding a message that keeps failing reads it too.
		err = guard(uid, func() error { s.fail(ctx, in, uid, herr); return nil })
		end()
		if err != nil {
			if err := s.setAside(ctx, box, uv, uid, message.Header{}, unreadable); err != nil {
				return err
			}
		}
	}
	s.lost = 0
	in.logout()
	if len(failed) > 0 {
		return filingError{errors.Join(failed...)}
	}
	return nil
}

// leastFailedFirst puts mail that has failed behind the rest, or a few messages
// that drop the connection would keep what follows them from being read.
func (s *Service) leastFailedFirst(ctx context.Context, box string, uv uint32, uids []msgUID) error {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT uid, attempts FROM mail_seen WHERE mailbox = ? AND uidvalidity = ? AND state = 'pending'`, box, uv)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	attempts := map[msgUID]int{}
	for rows.Next() {
		var uid msgUID
		var n int
		if err := rows.Scan(&uid, &n); err != nil {
			return err
		}
		attempts[uid] = n
	}
	slices.SortStableFunc(uids, func(a, b msgUID) int { return attempts[a] - attempts[b] })
	return rows.Err()
}

var errPanic = errors.New("mail: panic")

// guard keeps a panic over one message from ending the check.
func guard(uid msgUID, fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			logPanic("mail message caused a panic", v, "uid", uid)
			err = errPanic
		}
	}()
	return fn()
}

// logPanic logs a recovered panic. Its value may quote a message, so only a
// runtime error is logged in full.
func logPanic(msg string, v any, args ...any) {
	what := fmt.Sprintf("%T", v)
	if re, ok := v.(runtime.Error); ok {
		what = re.Error()
	}
	slog.Error(msg, append(args, "panic", what, "stack", string(debug.Stack()))...)
}

// begin counts a try at a message before the message is opened, so that a try the
// program did not outlive is known at the next start. tries is that count, this
// try included. end clears it, whether the try went well or not. A program told to
// stop, when parent ends, clears it too: a restart says nothing of the message.
//
// A count that could not be cleared is not added to: this run knows the try ended.
//
// The count is kept with the settings, not in a column of mail_seen, so that an
// older version still opens the database.
func (s *Service) begin(parent context.Context, ref string) (tries int, end func(), err error) {
	key := "mail.trying/" + ref
	_, over := s.triesOver.Load(key)
	if err := s.DB.W.QueryRowContext(parent, `INSERT INTO settings (key, value) VALUES (?1, '1')
		ON CONFLICT (key) DO UPDATE SET value = CASE WHEN ?2 THEN 1 ELSE value + 1 END RETURNING value`, key, over).Scan(&tries); err != nil {
		return 0, nil, err
	}
	s.triesOver.Delete(key)
	ended := sync.OnceFunc(func() {
		s.triesOver.Store(key, true)
		if _, err := s.DB.W.ExecContext(context.WithoutCancel(parent), `DELETE FROM settings WHERE key = ?`, key); err != nil {
			slog.Warn("mail try not taken back", "err", err)
			return
		}
		s.triesOver.Delete(key)
	})
	stop := context.AfterFunc(parent, ended)
	return tries, func() { stop(); ended() }, nil
}

// putAway puts away a message that no try at got to an end. The note and the
// outcome are written first, and only then its header read, for the note to say
// whose it was.
func (s *Service) putAway(ctx context.Context, in *inbox, uid msgUID) error {
	ref := messageRef(in.box, in.uv, uid)
	s.noteSkipped(ctx, ref, message.Header{}, "Archive stopped twice while reading this message, so it is not tried again. "+resting(in.cfg))
	if err := s.setAside(ctx, in.box, in.uv, uid, message.Header{}, neverEnded); err != nil {
		return err
	}
	if raw, _, found, err := in.header(ctx, uid); err == nil && found {
		e, err := readEntity(raw)
		if err == nil {
			s.nameSkipped(ctx, ref, e.Header)
		}
		// The outcome is already written, so a try that ends here too is not a third.
		if virusAtop(in.cfg, raw) {
			if err := s.refusePutAway(ctx, in, uid, e); err != nil {
				return err
			}
		}
	}
	return s.handle(ctx, in, uid)
}

// refusePutAway refuses, for its virus, a message put away unopened. e is its
// header, and nil where that cannot be parsed. No part of the message is read.
func (s *Service) refusePutAway(ctx context.Context, in *inbox, uid msgUID, e *entity) error {
	ref := messageRef(in.box, in.uv, uid)
	var h message.Header
	var told *confirmation
	if e != nil {
		var err error
		h = e.Header
		if told, err = s.refusal(ctx, in.cfg, e, false); err != nil {
			return err
		}
	}
	if err := s.recordOutcome(ctx, in.box, in.uv, uid, neverEnded, virusRefused, told); err != nil {
		return err
	}
	// The note that it stays is no longer true.
	if _, err := s.DB.W.ExecContext(ctx, `DELETE FROM mail_skipped WHERE ref = ?`, ref); err != nil {
		return err
	}
	s.noteOutcome(ctx, ref, h, virusRefused)
	return nil
}

// virusAtop reports a virus in raw, also where its whole header cannot be
// parsed: Amazon's block is on top, so it is parsed as far as its receipt.
func virusAtop(cfg settings.Mail, raw []byte) bool {
	e, err := readEntity(raw)
	if err != nil {
		at := bytes.Index(raw, []byte("\nX-SES-RECEIPT:"))
		if at < 0 {
			return false
		}
		end := bytes.IndexByte(raw[at+1:], '\n')
		if end < 0 {
			return false
		}
		if e, err = readEntity(append(slices.Clip(raw[:at+end+2]), "\r\n"...)); err != nil {
			return false
		}
	}
	return virusReason(cfg, e.Header) == reasonVirus
}

// The outcomes of mail put away without its work done.
const (
	unreadable = "skipped: unreadable message"
	neverEnded = "skipped: no try ended"
)

// setAside gives a message such an outcome, so that only its move is left to do.
// h names it in the list, where it is known.
func (s *Service) setAside(ctx context.Context, box string, uv uint32, uid msgUID, h message.Header, outcome string) error {
	r, err := s.DB.W.ExecContext(ctx, `INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, outcome, at) VALUES (?, ?, ?, 'pending', ?, ?)
		ON CONFLICT (mailbox, uidvalidity, uid) DO UPDATE SET outcome = excluded.outcome, attempts = 0 WHERE mail_seen.outcome = ''`,
		box, uv, uid, outcome, s.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		s.noteOutcome(ctx, messageRef(box, uv, uid), h, outcome)
	}
	return nil
}

// backingOff reports whether a failed message is still inside its wait, which
// doubles from two minutes per attempt up to an hour, so a failing message does
// not crowd new mail out of the poll.
func (s *Service) backingOff(ctx context.Context, box string, uv uint32, uid msgUID) bool {
	var attempts int
	var last int64
	err := s.DB.R.QueryRowContext(ctx, `SELECT attempts, last_attempt_at FROM mail_seen WHERE state = 'pending' AND attempts > 0 AND mailbox = ? AND uidvalidity = ? AND uid = ?`, box, uv, uid).Scan(&attempts, &last)
	if err != nil {
		return false
	}
	wait := maxBackoff
	if attempts < 6 {
		wait = time.Duration(1<<attempts) * time.Minute
	}
	return s.Now().Sub(time.Unix(last, 0)) < min(wait, maxBackoff)
}

// fail records a failed attempt on a message and leaves it in the read folder
// for the next poll. Past giveUpAfter it is held for an admin instead.
func (s *Service) fail(ctx context.Context, in *inbox, uid msgUID, cause error) {
	if !s.attempt(ctx, in.box, in.uv, uid, cause) {
		return
	}
	if err := s.giveUp(ctx, in, uid, headerOf(cause)); err != nil {
		slog.Warn("mail message could not be held", "uid", uid, "err", err)
	}
}

// attempt counts a failure against a message and reports whether it has failed
// long enough to be given up on.
func (s *Service) attempt(ctx context.Context, box string, uv uint32, uid msgUID, cause error) (overdue bool) {
	now := s.Now().Unix()
	slog.Warn("mail message failed, will retry", "uid", uid, "err", cause)
	if _, err := s.DB.W.ExecContext(ctx, `INSERT OR IGNORE INTO mail_seen (mailbox, uidvalidity, uid, state, at) VALUES (?, ?, ?, 'pending', ?)`, box, uv, uid, now); err != nil {
		slog.Warn("mail failure not recorded", "uid", uid, "err", err)
		return false
	}
	var first int64
	var outcome string
	err := s.DB.W.QueryRowContext(ctx, `UPDATE mail_seen SET attempts = attempts + 1,
		first_failed_at = CASE WHEN first_failed_at = 0 THEN ? ELSE first_failed_at END,
		last_attempt_at = ?
		WHERE mailbox = ? AND uidvalidity = ? AND uid = ? RETURNING first_failed_at, outcome`, now, now, box, uv, uid).Scan(&first, &outcome)
	if err != nil {
		slog.Warn("mail failure not recorded", "uid", uid, "err", err)
		return false
	}
	// With an outcome recorded only the move is failing; there is nothing to give up.
	return outcome == "" && now-first >= int64(giveUpAfter/time.Second)
}

// headedError is a failure on a message whose header was read.
type headedError struct {
	h message.Header
	error
}

func (e *headedError) Unwrap() error { return e.error }

func headerOf(err error) message.Header {
	var he *headedError
	if errors.As(err, &he) {
		return he.h
	}
	return message.Header{}
}

// giveUp turns a message that keeps failing into held mail and moves it. One
// that cannot be read is set aside instead. One that cannot be downloaded is
// left where it is, to be tried again.
func (s *Service) giveUp(ctx context.Context, in *inbox, uid msgUID, h message.Header) error {
	cfg, box, uv := in.cfg, in.box, in.uv
	raw, found, err := in.whole(ctx, uid)
	if err != nil || !found {
		return err
	}
	e, err := readEntity(raw)
	if err != nil {
		outcome := unreadable
		if virusAtop(cfg, raw) {
			outcome = virusRefused
		}
		if err := s.setAside(ctx, box, uv, uid, h, outcome); err != nil {
			return err
		}
		return s.handle(ctx, in, uid)
	}
	if virusReason(cfg, e.Header) == reasonVirus {
		told, err := s.refusal(ctx, cfg, e, true)
		if err != nil {
			return err
		}
		s.noteOutcome(ctx, messageRef(box, uv, uid), e.Header, virusRefused)
		if err := s.recordOutcome(ctx, box, uv, uid, "", virusRefused, told); err != nil {
			return err
		}
		return s.handle(ctx, in, uid)
	}
	outcome, err := s.hold(ctx, raw, fromAddress(e.Header), e, holdReason(cfg, e, reasonFailed), in, uid)
	if err != nil {
		return err
	}
	s.noteOutcome(ctx, messageRef(box, uv, uid), e.Header, outcome)
	// hold writes the outcome itself only when it holds or finds the store full.
	if _, err := s.DB.W.ExecContext(ctx, `UPDATE mail_seen SET outcome = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND outcome = ''`, outcome, box, uv, uid); err != nil {
		return err
	}
	return s.handle(ctx, in, uid)
}

// Claim gives the records kept without a mailbox to the one the saved settings
// name, or to none when they name no server, whichever kind of inbox is in use.
// Call it at start-up, before the settings can be changed.
func (s *Service) Claim(ctx context.Context) error {
	cfg, err := s.Settings.Mail(ctx)
	if err != nil {
		return err
	}
	cfg.Kind = settings.KindIMAP
	box := mailboxKey(cfg)
	if cfg.Host == "" {
		box = "none" // no mailbox's name lacks line breaks, so these are never matched
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		// '' is a record kept before mailboxes had names; the others name a standard port.
		for _, old := range []string{"", boxName(cfg, 143), boxName(cfg, 993)} {
			// An older version run again leaves such rows beside claimed ones; the claimed one stands.
			if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE mail_seen SET mailbox = ? WHERE mailbox = ?`, box, old); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM mail_seen WHERE mailbox = ?`, old); err != nil {
				return err
			}
		}
		return nil
	})
}

// pruneGone forgets messages of this mailbox the search no longer returns: pending ones and
// not-addressed skips at once, finished ones after the retention. A finished
// message still in the read folder is never forgotten, or it would be read again.
// Other inboxes' records go after the retention too, but not those of the other
// kind's saved inbox, which may be changed back to.
func (s *Service) pruneGone(ctx context.Context, in *inbox, found []msgUID) error {
	box, uv := in.box, in.uv
	other := in.cfg
	other.Kind = settings.KindSES
	if in.cfg.IsSES() {
		other.Kind = settings.KindIMAP
	}
	// Whether or not it is filled in enough to check: a name never read has no records.
	otherBox := mailboxKey(other)
	cutoff := s.Now().Add(-limits.MailSeenRetention).Unix()
	if _, err := s.DB.W.ExecContext(ctx, `DELETE FROM mail_seen WHERE mailbox NOT IN (?, ?) AND at < ?`, box, otherBox, cutoff); err != nil {
		return err
	}
	have := make(map[msgUID]bool, len(found))
	for _, u := range found {
		have[u] = true
	}
	const prunable = `(state = 'pending' OR outcome LIKE 'skipped: not addressed%' OR at < ?)`
	rows, err := s.DB.R.QueryContext(ctx, `SELECT uidvalidity, uid FROM mail_seen WHERE mailbox = ? AND `+prunable, box, cutoff)
	if err != nil {
		return err
	}
	type key struct{ uv, uid int64 }
	var gone []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.uv, &k.uid); err != nil {
			_ = rows.Close()
			return err
		}
		if k.uv != int64(uv) || !have[msgUID(k.uid)] {
			gone = append(gone, k)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil || len(gone) == 0 {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, k := range gone {
			if _, err := tx.ExecContext(ctx, `DELETE FROM mail_seen WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND `+prunable, box, k.uv, k.uid, cutoff); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) seen(ctx context.Context, box string, uv uint32, uid msgUID) (state, outcome string, err error) {
	err = s.DB.R.QueryRowContext(ctx, `SELECT state, outcome FROM mail_seen WHERE mailbox = ? AND uidvalidity = ? AND uid = ?`, box, uv, uid).Scan(&state, &outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return state, outcome, err
}

func (s *Service) handle(ctx context.Context, in *inbox, uid msgUID) error {
	box, uv := in.box, in.uv
	state, outcome, err := s.seen(ctx, box, uv, uid)
	if err != nil {
		return err
	}
	if state == "done" {
		return nil
	}
	if outcome == "" {
		if outcome, err = s.work(ctx, in, uid); err != nil || outcome == "" {
			return err
		}
	}
	if err := in.finish(ctx, uid, outcome); err != nil {
		return err
	}
	_, err = s.DB.W.ExecContext(ctx, `UPDATE mail_seen SET state = 'done' WHERE mailbox = ? AND uidvalidity = ? AND uid = ?`, box, uv, uid)
	return err
}

// notAddressed is the outcome of mail left alone for its address. It names the
// addresses accepted then.
func notAddressed(accepted []string) string {
	list := make([]string, len(accepted))
	for i, a := range accepted {
		list[i] = strings.ToLower(strings.TrimSpace(a))
	}
	slices.Sort(list)
	return "skipped: not addressed to " + strings.Join(list, ",")
}

// work does a message's work and returns its outcome; "" means the message is
// not addressed to the accepted addresses and was left alone.
func (s *Service) work(ctx context.Context, in *inbox, uid msgUID) (string, error) {
	cfg, box, uv := in.cfg, in.box, in.uv
	hdr, size, found, err := in.header(ctx, uid)
	if err != nil || !found {
		return "", err
	}
	// A header block that cannot be parsed names nobody; decide then finds the message unreadable.
	var h message.Header
	he, err := readEntity(hdr)
	if err == nil {
		h = he.Header
	}
	if err == nil && deliveredTo(h, cfg) == "" {
		// Recorded so that it is not downloaded again at every poll.
		_, err := s.DB.W.ExecContext(ctx, `INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, outcome, at) VALUES (?, ?, ?, 'done', ?, ?)
			ON CONFLICT (mailbox, uidvalidity, uid) DO UPDATE SET state = 'done', outcome = excluded.outcome, at = excluded.at
			WHERE mail_seen.state = 'pending' AND mail_seen.outcome = ''`,
			box, uv, uid, notAddressed(cfg.AcceptAddresses), s.Now().Unix())
		return "", err
	}
	// A record made by a failure to read the message names no Message-ID yet.
	if _, err := s.DB.W.ExecContext(ctx, `INSERT INTO mail_seen (mailbox, uidvalidity, uid, message_id, state, at) VALUES (?, ?, ?, ?, 'pending', ?)
		ON CONFLICT (mailbox, uidvalidity, uid) DO UPDATE SET message_id = excluded.message_id`,
		box, uv, uid, messageID(h), s.Now().Unix()); err != nil {
		return "", err
	}
	outcome, told, err := s.decide(ctx, in, size, uid)
	if err != nil {
		return "", &headedError{h, err}
	}
	s.noteOutcome(ctx, messageRef(box, uv, uid), h, outcome)
	if err := s.recordOutcome(ctx, box, uv, uid, "", outcome, told); err != nil {
		return "", err
	}
	return outcome, nil
}

// decide files or holds a message. It gives a confirmation only for one it filed
// for its sender and that a person sent, and none for a confirmation come back
// with nothing new to file.
func (s *Service) decide(ctx context.Context, in *inbox, size int64, uid msgUID) (string, *confirmation, error) {
	cfg := in.cfg
	if size > limits.MaxUploadBytes {
		// Its header still says whether it holds a virus.
		hdr, _, found, err := in.header(ctx, uid)
		if err != nil || !found {
			return "", nil, err
		}
		if !virusAtop(cfg, hdr) {
			return "skipped: message too large", nil, nil
		}
		var told *confirmation
		// Where the header cannot be parsed there is no sender to write to.
		if e, err := readEntity(hdr); err == nil {
			if told, err = s.refusal(ctx, cfg, e, false); err != nil {
				return "", nil, err
			}
		}
		return virusRefused, told, nil
	}
	raw, found, err := in.whole(ctx, uid)
	if err != nil || !found {
		return "", nil, err
	}
	e, err := readEntity(raw)
	if err != nil {
		if virusAtop(cfg, raw) {
			return virusRefused, nil, nil
		}
		return unreadable, nil, nil
	}
	if virusReason(cfg, e.Header) == reasonVirus {
		told, err := s.refusal(ctx, cfg, e, true)
		return virusRefused, told, err
	}
	from := fromAddress(e.Header)
	owner, known, err := s.owner(ctx, from)
	if err != nil {
		return "", nil, err
	}
	reason := holdReason(cfg, e, reasonUnknown)
	if known && reason == reasonUnknown {
		p, err := s.principal(ctx, owner)
		switch {
		case err != nil && !errors.Is(err, ErrNoUser):
			return "", nil, err
		case err == nil && p.Has(authz.Upload):
			n, listed, err := s.file(ctx, p, e, cfg, proof{senderProven(cfg, e), surelyProven(cfg, e)}, messageRef(in.box, in.uv, uid), nil)
			if err != nil {
				return "", nil, err
			}
			var told *confirmation
			// A confirmation forwarded back has lost Auto-Submitted, and an answer
			// to it would be forwarded too, without end.
			subject := subjectOf(e.Header)
			echo := letter.OwnSubject(subject) && !slices.ContainsFunc(listed, func(f letter.File) bool { return f.Was == letter.Filed })
			if !automatic(e.Header) && !echo {
				told = &confirmation{user: owner, subject: subject, inbox: deliveredTo(e.Header, cfg), messageID: messageID(e.Header), files: listed}
			}
			outcome := fmt.Sprintf("imported %d", n)
			if leftOut(listed) {
				outcome += inPart
			}
			return outcome, told, nil
		}
		// A user who cannot upload does not get documents filed for them.
		reason = reasonNoUpload
	}
	outcome, err := s.hold(ctx, raw, from, e, reason, in, uid)
	return outcome, nil, err
}

// virusRefused is the outcome of a message Amazon found a virus in: nothing of
// it is filed or held, and it is removed from the bucket.
const virusRefused = "refused: virus"

// refusal is the confirmation of a message with a virus: for a listed sender
// that the sender check vouches for, under the rules of any other, and nil for
// everybody else, or strangers could have mail sent at will. whole says that e
// is all of the message, so that the names of its files can be listed.
func (s *Service) refusal(ctx context.Context, cfg settings.Mail, e *entity, whole bool) (*confirmation, error) {
	from, subject := fromAddress(e.Header), subjectOf(e.Header)
	owner, known, err := s.owner(ctx, from)
	if err != nil || !known || forged(cfg, e) || automatic(e.Header) || letter.OwnSubject(subject) {
		return nil, err
	}
	var files []letter.File
	if whole {
		// The names are in the parts' headers: no file is opened.
		if _, err := eachAttachment(e, func(a attachment, _ io.Reader) error {
			name := a.Name
			if name == "" {
				name = unnamed(a.Index)
			}
			files = append(files, letter.File{Name: name, Was: letter.Virus})
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		// One with no name, so that the letter knows what to say.
		files = []letter.File{{Was: letter.Virus}}
	}
	return &confirmation{user: owner, subject: subject, inbox: deliveredTo(e.Header, cfg), messageID: messageID(e.Header), files: files}, nil
}

func readFolder(cfg settings.Mail) string {
	if cfg.ReadFolder == "" {
		return "INBOX"
	}
	return cfg.ReadFolder
}

// mailboxKey names the inbox UIDs belong to: for a mailbox the server, its port,
// the login and the folder, and for a bucket its region, name and folder. The
// standard ports are one mailbox, so changing how the connection is secured does
// not read it all again.
func mailboxKey(cfg settings.Mail) string {
	if cfg.IsSES() {
		return "ses\n" + cfg.SESRegion + "\n" + cfg.SESBucket + "\n" + ses.Folder(cfg.SESFolder)
	}
	port := mailPort(cfg)
	if port == 143 || port == 993 {
		port = 0
	}
	return boxName(cfg, port)
}

func boxName(cfg settings.Mail, port int) string {
	folder := readFolder(cfg)
	if strings.EqualFold(folder, "INBOX") {
		folder = "INBOX"
	}
	return strings.ToLower(cfg.Host) + "\n" + strconv.Itoa(port) + "\n" + strings.ToLower(cfg.Username) + "\n" + folder
}

// messageRef names a message across mailboxes.
func messageRef(box string, uv uint32, uid msgUID) string {
	return fmt.Sprintf("%s/%d/%d", box, uv, uid)
}

// sameFolder compares mailbox names; only INBOX ignores case.
func sameFolder(a, b string) bool {
	return a == b || strings.EqualFold(a, "INBOX") && strings.EqualFold(b, "INBOX")
}

// owner is the user mail from an address is filed for. An address listed by
// itself wins over its domain's "*@domain" row, even when its user is disabled.
func (s *Service) owner(ctx context.Context, from string) (id int64, known bool, err error) {
	at := strings.LastIndex(from, "@")
	if at < 1 {
		return 0, false, nil
	}
	err = s.DB.R.QueryRowContext(ctx, `SELECT s.user_id, u.disabled = 0 FROM mail_senders s JOIN users u ON u.id = s.user_id
		WHERE s.address IN (?1, '*' || ?2) ORDER BY s.address = ?1 DESC LIMIT 1`, from, from[at:]).Scan(&id, &known)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, known, err
}

// principal is the acting principal for a user mail is filed for, as the web
// sign-in builds it. A user who is gone or disabled is ErrNoUser.
func (s *Service) principal(ctx context.Context, userID int64) (authz.Principal, error) {
	p, err := s.Auth.PrincipalFor(ctx, userID)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		return p, ErrNoUser
	}
	return p, err
}

// inPart ends the outcome of a message whose original has to stay, since not all
// of it was read or filed.
const inPart = ", not all of it"

// leftOut reports whether the files of a message say so.
func leftOut(listed []letter.File) bool {
	return slices.ContainsFunc(listed, func(f letter.File) bool { return f.Was == letter.Kept })
}

// original says where a message is that is not filed whole, and how long.
func original(cfg settings.Mail, held bool) string {
	switch {
	case held:
		return "under Activity, for 30 days after it was held"
	case cfg.IsSES():
		return "in the inbox’s Amazon bucket, which deletes it after 30 days"
	}
	return "in the mailbox’s " + doneFolder(cfg) + " folder"
}

// file ingests each attachment of e as a document filed as p, up to
// limits.MaxMailFiles at a time, and names the rest as not filed. If any of the
// message is left out, the files end in letter.Kept, and the caller must not
// delete the original. ref names this
// message in the skipped list, and its ingest key when it has no Message-ID.
// held is set when the message is a held one. cfg's kind is the one the message
// came through, and sender is what was known of its sender as it came in. It returns the
// number of documents and what became of each file.
func (s *Service) file(ctx context.Context, p authz.Principal, e *entity, cfg settings.Mail, sender proof, ref string, held *heldFiling) (int, []letter.File, error) {
	base := messageID(e.Header)
	if base == "" {
		base = ref
	}
	detail := fromAddress(e.Header) + "\n" + subjectOf(e.Header)
	to := deliveredTo(e.Header, cfg)
	n, unread := 0, 0
	brought := 0 // of n, those that were not in the archive before this message or its last filing by hand
	var over []string
	listed := []letter.File{}
	made := map[int64]bool{}
	// list keeps one entry for each document.
	list := func(name string, document int64, was string) {
		if document != 0 {
			if made[document] {
				return
			}
			made[document] = true
		}
		listed = append(listed, letter.File{Name: name, Document: document, Was: was})
	}
	w, err := eachAttachment(e, func(a attachment, r io.Reader) error {
		name := a.Name
		if name == "" {
			name = unnamed(a.Index)
		}
		full := brought >= limits.MaxMailFiles
		leave := func() error {
			over = append(over, shorten(name))
			list(name, 0, letter.Over)
			return nil
		}
		if full && (held == nil || held.filed == 0) {
			return leave()
		}
		tr := &trackReader{r: r}
		var src io.Reader = tr
		if held != nil && held.filed > 0 {
			// Partly filed before: what is in already is not filed again. One attachment is read whole, never the message.
			data, err := io.ReadAll(tr)
			if held.read.err != nil {
				return held.read.err
			}
			if err != nil {
				unread++
				return nil
			}
			sum := sha256.Sum256(data)
			var found bool // for anyone: the mail is one, whoever it is filed for
			if err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents
				WHERE (sha256 = ?1 OR id IN (SELECT document_id FROM unlocked_papers WHERE locked_sha = ?1))
				AND source = 'email' AND source_detail = ?2)`,
				hex.EncodeToString(sum[:]), detail).Scan(&found); err != nil {
				return err
			}
			if found {
				n++
				return nil
			}
			if full {
				return leave()
			}
			src = bytes.NewReader(data)
		}
		res, err := s.Ingest.Ingest(ctx, p, ingest.Input{
			Reader: src, Filename: name, Source: "email", SourceDetail: detail,
			ReceivedAtAddress: to, VerifiedFrom: sender.from, MailProven: sender.sure, IngestKey: "mail:" + base + ":" + strconv.Itoa(a.Index),
		})
		switch {
		case held != nil && held.read.err != nil:
			return held.read.err
		case errors.Is(err, ingest.ErrUnsupported):
			s.noteSkipped(ctx, ref+":"+strconv.Itoa(a.Index), e.Header, "Unsupported file type: "+shorten(name))
			list(name, 0, letter.Kind)
			return nil
		case errors.Is(err, ingest.ErrTooLarge):
			s.noteSkipped(ctx, ref+":"+strconv.Itoa(a.Index), e.Header, "Attachment too large: "+shorten(name))
			list(name, 0, letter.Size)
			return nil
		case err != nil && tr.err != nil:
			unread++ // the part cannot be decoded; the rest of the message is still filed
			list(name, 0, letter.Damaged)
			return nil
		case err != nil:
			return err
		}
		n++
		// A repeat is this message's own document, made by an earlier try.
		was := letter.Filed
		if res.Duplicate && !res.Repeat {
			was = letter.Already
		} else {
			brought++
		}
		list(name, res.DocumentID, was)
		if held != nil {
			s.noteFiled(ctx, held.id, n)
		}
		return nil
	})
	if err == nil && held != nil {
		err = held.read.err
	}
	if err == nil {
		s.noteParts(ctx, ref, e.Header, w, len(w.unopened)+unread)
		for _, name := range w.unopened {
			list(name, 0, letter.Damaged)
		}
		where := original(cfg, held != nil)
		s.noteLeft(ctx, ref, e.Header, w.partial, over, where)
		if w.partial || len(over) > 0 {
			list(where, 0, letter.Kept)
		}
	}
	return n, listed, err
}

// trackReader remembers a read error, which tells a part that cannot be
// decoded from a failure of the ingest itself.
type trackReader struct {
	r   io.Reader
	err error
}

func (t *trackReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		t.err = err
	}
	return n, err
}
