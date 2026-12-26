// Package mail reads one IMAP mailbox and files the attachments of accepted
// messages as documents. Messages from senders that fail the checks are held
// for an admin.
//
// Each message goes pending, then its work is done (its outcome is recorded),
// then it is moved to the processed folder, then done. A crash at any point
// resumes the message; document ingest keys make a repeat harmless.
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
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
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
)

// Service polls the mailbox. All fields except Health and SecLog are required.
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
	// stored wraps a stored message as it is read, when set.
	stored func(io.Reader) io.Reader

	mu sync.Mutex // one poll at a time
	// lost counts the checks in a row that lost the connection with nothing read.
	lost    int
	wake    chan struct{}
	stateMu sync.Mutex
	checked time.Time
	lastErr string
	// progress says how far a backlog has got, while one is being read.
	progress string
	// filing holds the held messages being filed now.
	filingMu sync.Mutex
	filing   map[int64]bool
	// sums holds what attachmentSums has read.
	sums sync.Map
	// verdicts is what the sender check said of each listed held message, by trusted id and content.
	verdictMu sync.Mutex
	verdicts  map[string]bool
	// Checks are numbered as they begin: begun is the latest, done the latest
	// finished, and came the messages that one handled.
	begun, done, came int
}

// Status is the mailbox state shown in settings. State is "ok", "error" or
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

func (s *Service) record(err error) {
	s.stateMu.Lock()
	s.checked = s.Now()
	s.lastErr, s.progress = "", ""
	if err != nil {
		s.lastErr = friendly(err)
	}
	s.stateMu.Unlock()
	if s.Health != nil {
		var pe *proxyError
		switch {
		case err == nil:
			s.Health.Set(health.Mail, true, "checked")
		case errors.Is(err, secrets.ErrNeedsReentry), errors.Is(err, secrets.ErrHostMismatch):
			s.Health.SetFailed(health.Mail, health.FaultPassword, friendly(err), err.Error())
		case errors.As(err, &pe):
			s.Health.SetFailed(health.Mail, health.FaultProxy, pe.msg, err.Error())
		default:
			s.Health.Set(health.Mail, false, err.Error())
		}
	}
}

// Status reports the mailbox state and today's message count.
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
	s.stateMu.Unlock()
	st.Fault = st.Message
	switch {
	case cfg.Host == "":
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
// it is not a fault of the mailbox connection.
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
	conn, proxied, err := s.open(opening, addr, security == "none")
	if err != nil {
		return nil, nil, err
	}
	if security != "none" && security != "starttls" {
		tc := tls.Client(conn, &tls.Config{ServerName: host, NextProtos: []string{"imap"}, RootCAs: s.roots})
		if err := tc.HandshakeContext(opening); err != nil {
			_ = conn.Close()
			if proxied {
				err = cut(err, fmt.Sprintf("The proxy at HTTPS_PROXY opened a connection to %s and then closed it. It may only allow some servers or ports, so allow that address in the proxy.", addr))
			}
			return nil, nil, err
		}
		conn = tc
	}
	stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	if security != "starttls" {
		return imapclient.New(conn, nil), stop, nil
	}
	c, err = imapclient.NewStartTLS(conn, &imapclient.Options{TLSConfig: &tls.Config{ServerName: host, RootCAs: s.roots}})
	if err != nil {
		stop()
		if proxied {
			err = cut(err, fmt.Sprintf("The proxy at HTTPS_PROXY closed the connection during STARTTLS. It may only allow port 993: use port 993 with TLS, or allow %s in the proxy.", addr))
		}
		return nil, nil, err
	}
	return c, stop, nil
}

// connect dials, logs in and selects the read folder. The caller calls stop
// when finished with the client, which releases the context hook.
func (s *Service) connect(ctx context.Context) (c *imapclient.Client, cfg settings.Mail, uv uint32, stop func(), err error) {
	cfg, err = s.Settings.Mail(ctx)
	if err != nil {
		return nil, cfg, 0, nil, err
	}
	if cfg.Host == "" || len(cfg.AcceptAddresses) == 0 {
		return nil, cfg, 0, nil, errNotConfigured
	}
	pw, err := s.Secrets.Use(ctx, secrets.MailPassword, cfg.Host)
	if err != nil {
		return nil, cfg, 0, nil, fmt.Errorf("mail password: %w", err)
	}
	if cfg.Security == "" {
		cfg.Security = "tls"
	}
	addr, err := mailAddr(cfg)
	if err != nil {
		return nil, cfg, 0, nil, err
	}
	c, stopHook, err := s.dial(ctx, cfg.Security, addr)
	if err != nil {
		return nil, cfg, 0, nil, &stepError{"connect", err}
	}
	closeAll := func() { stopHook(); _ = c.Close() }
	if err := c.Login(cfg.Username, pw).Wait(); err != nil {
		closeAll()
		return nil, cfg, 0, nil, &stepError{"login", err}
	}
	folder := readFolder(cfg)
	sel, err := c.Select(folder, nil).Wait()
	if err != nil {
		closeAll()
		return nil, cfg, 0, nil, &stepError{"select " + strconv.Quote(folder), err}
	}
	return c, cfg, sel.UIDValidity, func() { stopHook() }, nil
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

// friendly turns a connection error into a sentence for the settings page.
func friendly(err error) string {
	var se *stepError
	var pe *proxyError
	switch {
	case errors.As(err, &pe):
		return pe.msg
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

// Test checks that the mailbox can be reached and the read folder opened. A
// failure comes back as a short sentence; the cause is behind it. Either way it
// counts as a check of the mailbox.
func (s *Service) Test(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	c, cfg, _, stop, err := s.connect(ctx)
	if err == nil {
		defer stop()
		_ = c.Logout().Wait()
		err = c.Close()
	}
	if cfg.Host != "" {
		s.record(err)
	}
	if err != nil {
		return &testError{friendly(err), err}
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
			s.record(err)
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
	c, cfg, uv, stop, err := s.connect(ctx)
	if errors.Is(err, errNotConfigured) {
		if cfg.Host != "" {
			s.record(err)
		}
		return nil
	}
	if err != nil {
		s.record(err)
		return err
	}
	defer stop()
	defer func() { _ = c.Close() }()
	defer func() {
		// The poll's own time running out, with mail getting through, is a backlog and no fault.
		if fresh > 0 && ctx.Err() != nil && parent.Err() == nil {
			s.record(nil)
			s.stateMu.Lock()
			s.progress = fmt.Sprintf("%d of %d read", read, total)
			s.stateMu.Unlock()
			s.Trigger()
			err = nil
			return
		}
		if errors.As(err, new(filingError)) {
			s.record(nil)
			return
		}
		s.record(err)
	}()

	box := mailboxKey(cfg)
	if err := s.PruneHeld(ctx); err != nil {
		return err
	}
	if err := s.pruneSkipped(ctx); err != nil {
		return err
	}
	uids, err := s.search(c, cfg.AcceptAddresses)
	if err != nil {
		return err
	}
	if err := s.pruneGone(ctx, box, uv, uids); err != nil {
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
		state, _, err := s.seen(ctx, box, uv, uid)
		if err != nil {
			return err
		}
		if state == "done" {
			read++
			continue
		}
		handle := func() error { return s.handle(ctx, c, cfg, uv, uid) }
		herr := guard(uid, handle)
		if errors.Is(herr, errPanic) {
			if herr = s.setAside(ctx, box, uv, uid, message.Header{}); herr == nil {
				herr = guard(uid, handle)
			}
		}
		if herr == nil {
			read++
			fresh++
			continue
		}
		expired := ctx.Err() != nil
		if expired || c.Noop().Wait() != nil {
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
		if err := guard(uid, func() error { s.fail(ctx, c, cfg, uv, uid, herr); return nil }); err != nil {
			if err := s.setAside(ctx, box, uv, uid, message.Header{}); err != nil {
				return err
			}
		}
	}
	s.lost = 0
	_ = c.Logout().Wait()
	if len(failed) > 0 {
		return filingError{errors.Join(failed...)}
	}
	return nil
}

// leastFailedFirst puts mail that has failed behind the rest, or a few messages
// that drop the connection would keep what follows them from being read.
func (s *Service) leastFailedFirst(ctx context.Context, box string, uv uint32, uids []imap.UID) error {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT uid, attempts FROM mail_seen WHERE mailbox = ? AND uidvalidity = ? AND state = 'pending'`, box, uv)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	attempts := map[imap.UID]int{}
	for rows.Next() {
		var uid imap.UID
		var n int
		if err := rows.Scan(&uid, &n); err != nil {
			return err
		}
		attempts[uid] = n
	}
	slices.SortStableFunc(uids, func(a, b imap.UID) int { return attempts[a] - attempts[b] })
	return rows.Err()
}

var errPanic = errors.New("mail: panic")

// guard keeps a panic over one message from ending the check.
func guard(uid imap.UID, fn func() error) (err error) {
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

// setAside gives a message the outcome of mail that cannot be read, so that
// only its move is left to do. h names it in the list, where it is known.
func (s *Service) setAside(ctx context.Context, box string, uv uint32, uid imap.UID, h message.Header) error {
	r, err := s.DB.W.ExecContext(ctx, `INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, outcome, at) VALUES (?, ?, ?, 'pending', 'skipped: unreadable message', ?)
		ON CONFLICT (mailbox, uidvalidity, uid) DO UPDATE SET outcome = excluded.outcome, attempts = 0 WHERE mail_seen.outcome = ''`,
		box, uv, uid, s.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		s.noteOutcome(ctx, messageRef(box, uv, uid), h, "skipped: unreadable message")
	}
	return nil
}

// backingOff reports whether a failed message is still inside its wait, which
// doubles from two minutes per attempt up to an hour, so a failing message does
// not crowd new mail out of the poll.
func (s *Service) backingOff(ctx context.Context, box string, uv uint32, uid imap.UID) bool {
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
func (s *Service) fail(ctx context.Context, c *imapclient.Client, cfg settings.Mail, uv uint32, uid imap.UID, cause error) {
	if !s.attempt(ctx, mailboxKey(cfg), uv, uid, cause) {
		return
	}
	if err := s.giveUp(ctx, c, cfg, uv, uid, headerOf(cause)); err != nil {
		slog.Warn("mail message could not be held", "uid", uid, "err", err)
	}
}

// attempt counts a failure against a message and reports whether it has failed
// long enough to be given up on.
func (s *Service) attempt(ctx context.Context, box string, uv uint32, uid imap.UID, cause error) (overdue bool) {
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
func (s *Service) giveUp(ctx context.Context, c *imapclient.Client, cfg settings.Mail, uv uint32, uid imap.UID, h message.Header) error {
	box := mailboxKey(cfg)
	sec := &imap.FetchItemBodySection{Peek: true}
	m, err := s.fetch(c, uid, sec)
	if err != nil || m == nil {
		return err
	}
	raw := m.FindBodySection(sec)
	e, err := readEntity(raw)
	if err != nil {
		if err := s.setAside(ctx, box, uv, uid, h); err != nil {
			return err
		}
		return s.handle(ctx, c, cfg, uv, uid)
	}
	outcome, err := s.hold(ctx, raw, fromAddress(e.Header), e, holdReason(cfg, e.Header, reasonFailed), cfg, uv, uid)
	if err != nil {
		return err
	}
	s.noteOutcome(ctx, messageRef(box, uv, uid), e.Header, outcome)
	// hold writes the outcome itself only when it holds or finds the store full.
	if _, err := s.DB.W.ExecContext(ctx, `UPDATE mail_seen SET outcome = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND outcome = ''`, outcome, box, uv, uid); err != nil {
		return err
	}
	return s.handle(ctx, c, cfg, uv, uid)
}

// Claim gives the records kept without a mailbox to the one the saved settings
// name, or to none when they name no server. Call it at start-up, before the settings can be changed.
func (s *Service) Claim(ctx context.Context) error {
	cfg, err := s.Settings.Mail(ctx)
	if err != nil {
		return err
	}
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
func (s *Service) pruneGone(ctx context.Context, box string, uv uint32, found []imap.UID) error {
	cutoff := s.Now().Add(-limits.MailSeenRetention).Unix()
	if _, err := s.DB.W.ExecContext(ctx, `DELETE FROM mail_seen WHERE mailbox <> ? AND at < ?`, box, cutoff); err != nil {
		return err
	}
	have := make(map[imap.UID]bool, len(found))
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
		if k.uv != int64(uv) || !have[imap.UID(k.uid)] {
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

// search finds candidates server-side; handle confirms them by parsing.
func (s *Service) search(c *imapclient.Client, accepted []string) ([]imap.UID, error) {
	var crit *imap.SearchCriteria
	notDeleted := []imap.Flag{imap.FlagDeleted}
	for _, a := range accepted {
		for _, k := range addressKeys {
			f := imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: k, Value: a}}}
			if crit == nil {
				crit = &f
				continue
			}
			crit = &imap.SearchCriteria{Or: [][2]imap.SearchCriteria{{*crit, f}}}
		}
	}
	// Without MOVE a processed message stays in the folder flagged deleted.
	crit.NotFlag = notDeleted
	data, err := c.UIDSearch(crit, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	// AllUIDs panics on an answer holding "*".
	if set, ok := data.All.(imap.UIDSet); ok && set.Dynamic() {
		return nil, errors.New(`search: the server answered with "*"`)
	}
	return data.AllUIDs(), nil
}

func (s *Service) seen(ctx context.Context, box string, uv uint32, uid imap.UID) (state, outcome string, err error) {
	err = s.DB.R.QueryRowContext(ctx, `SELECT state, outcome FROM mail_seen WHERE mailbox = ? AND uidvalidity = ? AND uid = ?`, box, uv, uid).Scan(&state, &outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return state, outcome, err
}

func (s *Service) handle(ctx context.Context, c *imapclient.Client, cfg settings.Mail, uv uint32, uid imap.UID) error {
	box := mailboxKey(cfg)
	state, outcome, err := s.seen(ctx, box, uv, uid)
	if err != nil {
		return err
	}
	if state == "done" {
		return nil
	}
	if outcome == "" {
		if outcome, err = s.work(ctx, c, cfg, uv, uid); err != nil || outcome == "" {
			return err
		}
	}
	// Moving a message into the folder it is in would give it a new UID, and it would be read again.
	if cfg.ProcessedFolder != "" && !sameFolder(cfg.ProcessedFolder, readFolder(cfg)) {
		if err := s.move(c, uid, cfg.ProcessedFolder); err != nil {
			return err
		}
	}
	_, err = s.DB.W.ExecContext(ctx, `UPDATE mail_seen SET state = 'done' WHERE mailbox = ? AND uidvalidity = ? AND uid = ?`, box, uv, uid)
	return err
}

func (s *Service) fetch(c *imapclient.Client, uid imap.UID, sec *imap.FetchItemBodySection) (*imapclient.FetchMessageBuffer, error) {
	opts := &imap.FetchOptions{UID: true, RFC822Size: true}
	if sec != nil {
		opts.BodySection = []*imap.FetchItemBodySection{sec}
	}
	msgs, err := c.Fetch(imap.UIDSetNum(uid), opts).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	return msgs[0], nil
}

// work does a message's work and returns its outcome; "" means the message is
// not addressed to the accepted addresses and was left alone.
func (s *Service) work(ctx context.Context, c *imapclient.Client, cfg settings.Mail, uv uint32, uid imap.UID) (string, error) {
	hdrSec := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
	m, err := s.fetch(c, uid, hdrSec)
	if err != nil || m == nil {
		return "", err
	}
	box := mailboxKey(cfg)
	// A header block that cannot be parsed names nobody; decide then finds the message unreadable.
	var h message.Header
	he, err := readEntity(m.FindBodySection(hdrSec))
	if err == nil {
		h = he.Header
	}
	if err == nil && deliveredTo(h, cfg.AcceptAddresses) == "" {
		// Recorded so the search that matched it is not answered by a download every poll.
		_, err := s.DB.W.ExecContext(ctx, `INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, outcome, at) VALUES (?, ?, ?, 'done', 'skipped: not addressed to the mailbox', ?)
			ON CONFLICT (mailbox, uidvalidity, uid) DO UPDATE SET state = 'done', outcome = excluded.outcome, at = excluded.at
			WHERE mail_seen.state = 'pending' AND mail_seen.outcome = ''`,
			box, uv, uid, s.Now().Unix())
		return "", err
	}
	if _, err := s.DB.W.ExecContext(ctx, `INSERT OR IGNORE INTO mail_seen (mailbox, uidvalidity, uid, message_id, state, at) VALUES (?, ?, ?, ?, 'pending', ?)`,
		box, uv, uid, messageID(h), s.Now().Unix()); err != nil {
		return "", err
	}
	outcome, err := s.decide(ctx, c, cfg, m.RFC822Size, uv, uid)
	if err != nil {
		return "", &headedError{h, err}
	}
	s.noteOutcome(ctx, messageRef(box, uv, uid), h, outcome)
	if _, err := s.DB.W.ExecContext(ctx, `UPDATE mail_seen SET outcome = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND outcome = ''`, outcome, box, uv, uid); err != nil {
		return "", err
	}
	return outcome, nil
}

func (s *Service) decide(ctx context.Context, c *imapclient.Client, cfg settings.Mail, size int64, uv uint32, uid imap.UID) (string, error) {
	if size > limits.MaxUploadBytes {
		return "skipped: message too large", nil
	}
	sec := &imap.FetchItemBodySection{Peek: true}
	m, err := s.fetch(c, uid, sec)
	if err != nil || m == nil {
		return "", err
	}
	raw := m.FindBodySection(sec)
	e, err := readEntity(raw)
	if err != nil {
		return "skipped: unreadable message", nil
	}
	from := fromAddress(e.Header)
	owner, known, err := s.owner(ctx, from)
	if err != nil {
		return "", err
	}
	reason := holdReason(cfg, e.Header, reasonUnknown)
	if known && reason != reasonAuth {
		p, err := s.principal(ctx, owner)
		switch {
		case err != nil && !errors.Is(err, ErrNoUser):
			return "", err
		case err == nil && p.Has(authz.Upload):
			n, err := s.file(ctx, p, e, cfg, messageRef(mailboxKey(cfg), uv, uid), nil)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("imported %d", n), nil
		}
		// A user who cannot upload does not get documents filed for them.
		reason = reasonNoUpload
	}
	return s.hold(ctx, raw, from, e, reason, cfg, uv, uid)
}

func readFolder(cfg settings.Mail) string {
	if cfg.ReadFolder == "" {
		return "INBOX"
	}
	return cfg.ReadFolder
}

// mailboxKey names the mailbox UIDs belong to: the server, its port, the login
// and the folder. The standard ports are one mailbox, so changing how the
// connection is secured does not read it all again.
func mailboxKey(cfg settings.Mail) string {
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
func messageRef(box string, uv uint32, uid imap.UID) string {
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

func (s *Service) move(c *imapclient.Client, uid imap.UID, dest string) error {
	list, err := c.List("", dest, nil).Collect()
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if len(list) == 0 {
		if err := c.Create(dest, nil).Wait(); err != nil {
			return fmt.Errorf("create folder: %w", err)
		}
	}
	set := imap.UIDSetNum(uid)
	if c.Caps().Has(imap.CapMove) {
		if _, err := c.Move(set, dest).Wait(); err != nil {
			return fmt.Errorf("move: %w", err)
		}
		return nil
	}
	if _, err := c.Copy(set, dest).Wait(); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	flags := &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}
	if err := c.Store(set, flags, nil).Close(); err != nil {
		return fmt.Errorf("flag deleted: %w", err)
	}
	// Without UIDPLUS a plain expunge would remove other flagged messages; leave this one flagged.
	if c.Caps().Has(imap.CapUIDPlus) {
		if err := c.UIDExpunge(set).Close(); err != nil {
			return fmt.Errorf("expunge: %w", err)
		}
	}
	return nil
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

// file ingests each attachment of e as a document filed as p. ref names this
// message in the skipped list, and its ingest key when it has no Message-ID.
// held is set when the message is a held one.
func (s *Service) file(ctx context.Context, p authz.Principal, e *message.Entity, cfg settings.Mail, ref string, held *heldFiling) (int, error) {
	base := messageID(e.Header)
	if base == "" {
		base = ref
	}
	detail := fromAddress(e.Header) + "\n" + subjectOf(e.Header)
	to := deliveredTo(e.Header, cfg.AcceptAddresses)
	proven := provenSender(e.Header, trustedAuthserv(cfg))
	n, unread := 0, 0
	w, err := eachAttachment(e, func(a attachment, r io.Reader) error {
		name := a.Name
		if name == "" {
			name = "attachment-" + strconv.Itoa(a.Index+1)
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
			if err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE sha256 = ? AND source = 'email' AND source_detail = ?)`,
				hex.EncodeToString(sum[:]), detail).Scan(&found); err != nil {
				return err
			}
			if found {
				n++
				return nil
			}
			src = bytes.NewReader(data)
		}
		_, err := s.Ingest.Ingest(ctx, p, ingest.Input{
			Reader: src, Filename: name, Source: "email", SourceDetail: detail,
			ReceivedAtAddress: to, VerifiedFrom: proven, IngestKey: "mail:" + base + ":" + strconv.Itoa(a.Index),
		})
		switch {
		case held != nil && held.read.err != nil:
			return held.read.err
		case errors.Is(err, ingest.ErrUnsupported):
			s.noteSkipped(ctx, ref+":"+strconv.Itoa(a.Index), e.Header, "Unsupported file type: "+shorten(name))
			return nil
		case errors.Is(err, ingest.ErrTooLarge):
			s.noteSkipped(ctx, ref+":"+strconv.Itoa(a.Index), e.Header, "Attachment too large: "+shorten(name))
			return nil
		case err != nil && tr.err != nil:
			unread++ // the part cannot be decoded; the rest of the message is still filed
			return nil
		case err != nil:
			return err
		}
		n++
		if held != nil {
			s.noteFiled(ctx, held.id, n)
		}
		return nil
	})
	if err == nil && held != nil {
		err = held.read.err
	}
	if err == nil {
		s.noteParts(ctx, ref, e.Header, w, w.unread+unread)
	}
	return n, err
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
