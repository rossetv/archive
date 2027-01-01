// Package app builds the running archive: it opens the database and the
// stores, wires the services to each other and exposes the HTTP handler and
// the background services.
package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/authz/system"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/confirm"
	"github.com/rossetv/archive/internal/copycheck"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/handover"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/maintenance"
	"github.com/rossetv/archive/internal/mcp"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/reprocess/runner"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
	"github.com/rossetv/archive/internal/unlock"
	"github.com/rossetv/archive/internal/uploadlink"
	"github.com/rossetv/archive/internal/web"
)

// Config says where the install keeps its data. Everything else is a setting.
type Config struct {
	// Data is the data folder.
	Data string
	// KeyFile is the secrets key file; empty means archive.key in Data.
	KeyFile string
	// Addr is the listen address; it only names the address in links printed
	// before a public URL is set.
	Addr string
	// AIOptions go to every AI client made; tests point them at a fake server.
	AIOptions []ai.Option
	// Base, when set, replaces the public URL as the base of a recovery link.
	Base string
	// DropReadDeadline is the time a body without a sign-in has to arrive; zero,
	// as outside tests, means limits.DropReadDeadline.
	DropReadDeadline time.Duration
	// RuleLookDelay is web.SettingsDeps' own; zero, as outside tests, is its default.
	RuleLookDelay time.Duration
	// Handover lists the apps Claude may have documents copied to.
	Handover []handover.Target
	// AppsDoor says links for other apps are taken at AppsDoor alone, and no longer at /drop.
	AppsDoor bool
	// UploadURL is the address public links are made at; empty means /drop of the public URL.
	UploadURL string
}

const (
	// publicRatePerMinute caps the unauthenticated endpoints per caller address.
	publicRatePerMinute = 60
	// jobWorkers is how many jobs run at once. Most of a job is the wait for the
	// AI's answer, or for another paper to have made its new names; the limiter of
	// the calls, the room for page pictures and the shared decode slot bound the rest.
	jobWorkers = 96
)

// App is the wired archive.
type App struct {
	DB       *db.DB
	Files    *files.Store
	Settings *settings.Store
	Secrets  *secrets.Store
	Auth     *auth.Service
	Queue    *jobs.Queue
	Ingest   *ingest.Service
	Store    *store.Store
	Taxonomy *taxonomy.Service
	Health   *health.Registry
	// Heavy is the one slot shared by every image and PDF page decode.
	Heavy       imaging.Heavy
	PDF         *pdf.Engine
	Pipeline    *pipeline.Pipeline
	Copies      *copycheck.Service
	Mail        *mail.Service
	Confirm     *confirm.Service
	Maintenance *maintenance.Service
	OAuth       *oauth.Server
	Uploads     *uploadlink.Service
	// StopUploads cuts off what upload links are still being sent and the unlocking still at work,
	// for when the program stops.
	StopUploads context.CancelFunc
	// Handler serves the web app, the OAuth endpoints, upload links and /mcp.
	Handler http.Handler
	// PublicDoor and AppsDoor each serve POST /drop for one kind of link, for a listener of its own.
	PublicDoor, AppsDoor http.Handler

	// life is done when the app closes; stop ends it.
	life   context.Context
	stop   context.CancelFunc
	runner *jobs.Runner
	// unlocks takes the password off locked PDFs.
	unlocks *unlock.Service
	// reprocess carries the reprocessing runs on.
	reprocess *runner.Runner
	// checkRules has the AI look through the rules unasked until its context ends.
	checkRules func(context.Context)
	seclog     *seclog.Log
	mcpAuth    *mcpVerifier
	now        func() time.Time
}

// New opens the data folder and wires everything. Close it when done.
func New(ctx context.Context, cfg Config) (*App, error) {
	if err := os.MkdirAll(cfg.Data, 0o700); err != nil {
		return nil, err
	}
	// Before anything is made there.
	if err := checkNothingLeftBehind(cfg.Data); err != nil {
		return nil, err
	}
	keyFile := cfg.KeyFile
	if keyFile == "" {
		keyFile = filepath.Join(cfg.Data, "archive.key")
	}
	key, _, err := secrets.LoadOrCreateKey(keyFile)
	if err != nil {
		return nil, err
	}
	d, err := db.Open(ctx, filepath.Join(cfg.Data, "archive.db"))
	if err != nil {
		return nil, err
	}
	if err := classify.FileUnread(ctx, d, time.Now()); err != nil {
		_ = d.Close()
		return nil, err
	}
	// Before the workers start, so that no job of this start holds a paper back.
	if err := pipeline.ReleaseDates(ctx, d, time.Now()); err != nil {
		_ = d.Close()
		return nil, err
	}
	a, err := wire(ctx, d, cfg, key)
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	return a, nil
}

func wire(ctx context.Context, d *db.DB, cfg Config, key secrets.Key) (*App, error) {
	a := &App{DB: d, now: time.Now, Health: health.New(), Heavy: imaging.NewHeavy()}
	// cache/ holds only what Archive can build again.
	a.PDF = pdf.New(pdf.WithHeavy(a.Heavy), pdf.WithIdle(limits.PdfiumIdleClose),
		pdf.WithCacheDir(filepath.Join(cfg.Data, "cache", "pdfium")))
	a.Files = files.New(filepath.Join(cfg.Data, "files"))
	a.Settings = settings.New(d)

	var err error
	if a.Secrets, err = secrets.New(ctx, d, key); err != nil {
		return nil, err
	}
	sealer, err := newSealer(key)
	if err != nil {
		return nil, err
	}
	seclogs := seclog.New(d)
	a.seclog = seclogs
	a.Auth = &auth.Service{DB: d, Sealer: sealer, Now: a.now}
	a.Queue = jobs.NewQueue(d)
	a.Ingest = &ingest.Service{DB: d, Files: a.Files, Queue: a.Queue, Now: a.now, IndexMeta: search.IndexMeta}
	a.Store = store.New(d)
	a.Store.Search, a.Store.Snippet = searchFunc(d), snippetFunc(d)
	a.Taxonomy = &taxonomy.Service{DB: d, Now: a.now, Reindex: store.Reindex}

	if err := ensureDefaultCollection(ctx, d); err != nil {
		return nil, err
	}

	clients := pipeline.SecretClients(a.Secrets, cfg.AIOptions...)
	attrs := &attrchange.Service{DB: d, Now: a.now, Client: ruleClient(a.Settings, clients)}
	a.Pipeline = pipeline.New(pipeline.Deps{DB: d, Settings: a.Settings, Files: a.Files, PDF: a.PDF, Heavy: a.Heavy,
		Queue: a.Queue, Client: clients, Health: a.Health, Now: a.now})
	a.Copies = &copycheck.Service{DB: d, Files: a.Files, PDF: a.PDF, Heavy: a.Heavy, Queue: a.Queue, Now: a.now, Ask: a.Pipeline.AskCopies,
		Keep: func(ctx context.Context, pair int64, keep string) (bool, error) {
			return a.Store.KeepScan(ctx, system.Principal(), pair, keep)
		}}
	a.Pipeline.Copies = a.Copies
	a.Store.Wake = func() {
		a.Queue.Wake()
		a.Copies.Wake()
	}
	a.life, a.stop = context.WithCancel(context.WithoutCancel(ctx))
	var stopping context.Context
	stopping, a.StopUploads = context.WithCancel(a.life)
	a.unlocks = &unlock.Service{DB: d, Files: a.Files, PDF: a.PDF, Secrets: a.Secrets, Ingest: a.Ingest, Store: a.Store,
		ReadAfresh: a.Pipeline.ReadAfresh, Wake: a.Queue.Wake, Now: a.now, Life: stopping}
	a.Pipeline.Unlock = a.unlocks.Arrived
	// The form that asks for the attributes is tried again when they change, and
	// with another provider, model or key. It runs on its own.
	tryForm := func() { a.Pipeline.TryForm(a.life) }
	redo := a.reprocessing(d)
	a.reprocess = runner.New(redo)
	redo.Wake = a.reprocess.Wake
	a.Settings.OnChange = func(ctx context.Context, key string) {
		a.Pipeline.SettingsChanged(ctx, key)
		if key == settings.KeyAI {
			tryForm()
		}
		a.reprocess.Wake()
	}
	a.runner = &jobs.Runner{
		Queue:    a.Queue,
		Handlers: a.Pipeline.Handlers(),
		Workers:  jobWorkers,
		OnRetry:  a.Pipeline.OnRetry,
		OnFailed: a.Pipeline.OnFailed,
	}

	a.Mail = &mail.Service{DB: d, Files: a.Files, Ingest: a.Ingest, Secrets: a.Secrets, Settings: a.Settings, Auth: a.Auth, Health: a.Health, SecLog: seclogs, Now: a.now, Heavy: a.Heavy}
	if err := a.Mail.Claim(ctx); err != nil {
		return nil, err
	}
	a.Confirm = &confirm.Service{DB: d, Settings: a.Settings, Secrets: a.Secrets, Auth: a.Auth, Health: a.Health, Now: a.now}
	a.OAuth = &oauth.Server{DB: d, Auth: a.Auth, Settings: a.Settings, Log: seclogs, Now: a.now,
		Session:    a.webSession,
		SignInPath: "/#/login",
		ClientIP:   a.clientIP,
	}
	a.Maintenance = &maintenance.Service{DB: d, Files: a.Files, Settings: a.Settings, Auth: a.Auth, Mail: a.Mail, OAuth: a.OAuth,
		Jobs: a.Queue, SecLog: seclogs, Attributes: attrs, Reprocess: redo, DataDir: cfg.Data, Now: a.now}
	a.Files.InUse = a.Maintenance.KeepsPictures
	a.Uploads = &uploadlink.Service{DB: d, Ingest: a.Ingest, PrincipalFor: a.Auth.PrincipalFor, PublicURL: a.Settings.PublicURL, Now: a.now, Log: seclogs}
	a.Uploads.Stopping = stopping

	verifier := cfaccess.NewVerifier()
	passkeys := &passkey.Service{DB: d, Auth: a.Auth, PublicURL: a.Settings.PublicURL, Now: a.now}
	authDeps := web.AuthDeps{Auth: a.Auth, Settings: a.Settings, SecLog: seclogs, Passkeys: passkeys, Now: a.now,
		Verifier:  verifier,
		RateLimit: newLimiter(publicRatePerMinute, a.now).limited}
	docs := &web.Docs{Store: a.Store, DB: d, Files: a.Files, PDF: a.PDF, Heavy: a.Heavy, Ingest: a.Ingest, Taxonomy: a.Taxonomy, Attributes: attrs,
		StepUp: passkeys, Rerun: rerunner{a.Pipeline}, Mail: a.Mail, SecLog: seclogs, Warnings: a.warnings, Reprocess: redo, Unlock: a.unlocks}
	hearing := newMeaning(a.Settings, clients, a.now)
	docs.Meaning = hearing
	areas := docs.Areas()
	areas.Session = web.SessionArea(web.SessionDeps{AuthDeps: authDeps, Health: a.Health, ActivityCount: a.activityCount})
	areas.Auth = web.AuthArea(authDeps)
	own := web.NewSettings(web.SettingsDeps{DB: d, Auth: a.Auth, Store: a.Settings, Secrets: a.Secrets, Taxonomy: a.Taxonomy, Attributes: attrs,
		Mail: a.Mail, Confirm: a.Confirm, Maintenance: a.Maintenance, OAuth: a.OAuth, Log: seclogs, Health: a.Health, Now: a.now,
		Reprocess: redo,
		Unlock:    a.unlocks,
		Verifier:  verifier,
		Stopping:  stopping,
		Paused:    a.Pipeline.Limiter.Paused,
		NewAI:     func(p ai.Provider, key string) *ai.Client { return ai.New(p, key, cfg.AIOptions...) },
		Restart: func(ctx context.Context, p ai.Provider) {
			a.Pipeline.RestartStopped(ctx, p)
			a.reprocess.Wake()
		},
		Reindex: func(ctx context.Context) (bool, int) {
			r, err := a.Pipeline.ReindexStatus(ctx)
			if err != nil {
				return false, 0
			}
			return r.Running, r.Percent
		},
		RuleLookDelay: cfg.RuleLookDelay})
	areas.Settings = own.Area()
	a.checkRules = own.CheckRules
	docs.Clearer = own.Clearer
	// An attribute turned on or off changes what a rule may ask for.
	attrs.Changed = func() {
		tryForm()
		a.reprocess.Wake()
		own.WakeRules()
	}

	reg := web.Routes(areas)
	a.mountPublic(reg)
	// A count of its own: requests to upload links must not use up what signing in needs.
	drops := newLimiter(publicRatePerMinute, a.now)
	drops.refused = func(ctx context.Context, ip string) {
		if err := seclogs.WriteSampled(ctx, seclog.UploadRefused, "rate limit", ip, nil); err != nil {
			slog.Error("app: write security log", "err", err)
		}
	}
	a.Uploads.AppsDoorSet, a.Uploads.PublicLinkBase = cfg.AppsDoor, cfg.UploadURL
	a.Uploads.Free = func() (uint64, error) { return a.Files.FreeSpace(filepath.Join(cfg.Data, "files")) }
	wait := cmp.Or(cfg.DropReadDeadline, limits.DropReadDeadline)
	// The public door's caller is a proxy on a socket, which names the address it speaks for.
	a.PublicDoor = door(drops.limited(a.Uploads.Door(true)), wait, func(r *http.Request) string {
		ip, err := netip.ParseAddr(r.Header.Get("X-Real-IP"))
		if err != nil {
			return ""
		}
		return ip.String()
	})
	a.AppsDoor = door(drops.limited(a.Uploads.Door(false)), wait, func(r *http.Request) string {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		return ip
	})
	shell := web.New(web.Deps{Auth: a.Auth, Settings: a.Settings, Verifier: verifier, SecLog: seclogs, Static: staticFS(), Now: a.now, DropLimit: drops.limited, DropReadDeadline: cfg.DropReadDeadline}, reg)

	a.mcpAuth = &mcpVerifier{a: a, cf: verifier, log: seclogs}
	var hand *handover.Client
	if len(cfg.Handover) > 0 {
		hand = handover.New(cfg.Handover)
	}
	mcpHandler := mcp.New(mcp.Deps{Handover: hand, Files: a.Files, Heavy: a.Heavy,
		Verifier: a.mcpAuth, DB: d, Store: a.Store, Taxonomy: a.Taxonomy, Attributes: attrs,
		Uploads: a.Uploads, Health: a.Health, SecLog: seclogs, Rerun: rerunner{a.Pipeline}, Reprocess: redo, Meaning: a.connectorMeaning(hearing), Pages: docs.PageJPEG, PublicURL: a.Settings.PublicURL, ClientIP: a.clientIP})
	mux := http.NewServeMux()
	mcpHandler = a.accessTokenFirst(mcpHandler)
	mux.Handle("/mcp", mcpHandler)
	mux.Handle("/mcp/", mcpHandler)
	mux.Handle("/", shell)
	// Over the mux, so that /mcp and the mux's own redirects have the limit too.
	limited := web.ReadWithin(cmp.Or(cfg.DropReadDeadline, limits.DropReadDeadline), mux)
	a.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Past the mux, which would answer an untidy path with a redirect.
		if web.UnderDrop(r.URL) {
			shell.ServeHTTP(w, r)
			return
		}
		limited.ServeHTTP(w, r)
	})
	// Here, as no port is open yet, so no upload is writing one.
	a.Files.MindTemporaries(a.life)
	return a, nil
}

// reprocessing is the service that goes through filed documents again.
func (a *App) reprocessing(d *db.DB) *reprocess.Service {
	return &reprocess.Service{DB: d, Filer: a.Pipeline, Now: a.now,
		UndoRun: func(ctx context.Context, p authz.Principal, batch string) ([]api.SkippedDocument, error) {
			_, left, err := a.Store.UndoRun(ctx, p, batch)
			out := make([]api.SkippedDocument, len(left))
			for i, l := range left {
				out[i] = api.SkippedDocument{ID: l.ID, Why: l.Why}
			}
			return out, err
		},
		RunChanges: a.Store.RunChanges,
		RunCounts:  a.Store.RunCounts,
	}
}

// door gives h what a listener of its own lacks: a short time for a body to
// arrive, and the caller's address as from reads it.
func door(h http.Handler, wait time.Duration, from func(*http.Request) string) http.Handler {
	return web.ReadWithin(wait, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(web.WithClientIP(r.Context(), from(r))))
	}))
}

// mountPublic adds the routes that need no web sign-in: upload links and the
// OAuth endpoints, which exist only while sign-in is direct.
func (a *App) mountPublic(reg *web.Registry) {
	rl := newLimiter(publicRatePerMinute, a.now)
	oauthH := a.directOnly(a.OAuth.Handler())
	limitedOAuth := rl.limited(oauthH)
	for _, rt := range []struct {
		method, pattern string
		h               http.Handler
	}{
		{"POST", "/drop", a.Uploads.Handler()},
		{"GET", "/.well-known/oauth-protected-resource", oauthH},
		{"GET", "/.well-known/oauth-protected-resource/mcp", oauthH},
		{"GET", "/.well-known/oauth-authorization-server", oauthH},
		{"POST", "/oauth/register", limitedOAuth},
		{"GET", "/oauth/authorize", oauthH},
		{"POST", "/oauth/authorize", oauthH},
		{"POST", "/oauth/token", limitedOAuth},
	} {
		reg.HandlePublic(rt.method, rt.pattern, rt.h.ServeHTTP)
	}
}

// accessTokenFirst makes the Access assertion the token MCP checks in
// Cloudflare mode: Access may pass the client's own bearer through, and that
// one is not an Access token. Direct mode keeps the bearer.
func (a *App) accessTokenFirst(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		r = r.WithContext(context.WithValue(r.Context(), mcpWriterKey{}, w))
		if tok := cfaccess.TokenFrom(r); tok != "" {
			mode, err := a.Settings.SignIn(r.Context())
			if err != nil {
				slog.Error("app: read sign-in mode", "err", err)
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			if mode.Mode == settings.ModeCloudflare {
				r = r.Clone(context.WithValue(r.Context(), mcpAddrKey{}, a.clientIP(r)))
				r.Header.Set("Authorization", "Bearer "+tok)
			}
		}
		h.ServeHTTP(w, r)
	})
}

// directOnly answers 404 while sign-in goes through Cloudflare Access.
func (a *App) directOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode, err := a.Settings.SignIn(r.Context())
		if err != nil {
			slog.Error("app: read sign-in mode", "err", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if mode.Mode == settings.ModeCloudflare {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// webSession names the person signed in to the web app by cookie, for the
// OAuth authorize page. A recovery session does not count.
func (a *App) webSession(r *http.Request) (userID, sessionID int64, ok bool) {
	c, err := r.Cookie(web.SessionCookie)
	if err != nil || c.Value == "" {
		return 0, 0, false
	}
	s, err := a.Auth.LookupSession(r.Context(), c.Value)
	if err != nil || s.Kind != auth.KindNormal {
		return 0, 0, false
	}
	return s.UserID, s.ID, true
}

// mcpVerifier checks bearer tokens by the sign-in mode in force: Archive's own
// OAuth tokens in direct mode, Access tokens in Cloudflare mode.
type mcpVerifier struct {
	a   *App
	cf  *cfaccess.Verifier
	log *seclog.Log

	writes  sync.WaitGroup // records of Claude's use still being written
	writing sync.Map       // the user ids they are for

	mu      sync.Mutex
	refused map[string]time.Time // last time a refused email was logged
}

// mcpAddrKey carries the caller's address from the request to Verify.
type mcpAddrKey struct{}

// mcpWriterKey carries the response writer to Verify, to lift the body's time limit.
type mcpWriterKey struct{}

const (
	maxSeenTokens   = 1000
	refusedLogEvery = time.Hour
	claudeUsedEvery = 5 * time.Minute
)

func (v *mcpVerifier) Verify(ctx context.Context, token string) (authz.Principal, error) {
	p, err := v.verify(ctx, token)
	if w, ok := ctx.Value(mcpWriterKey{}).(http.ResponseWriter); ok && err == nil {
		web.LiftReadDeadline(w)
	}
	return p, err
}

func (v *mcpVerifier) verify(ctx context.Context, token string) (authz.Principal, error) {
	mode, err := v.a.Settings.SignIn(ctx)
	if err != nil {
		return authz.Principal{}, err
	}
	if mode.Mode != settings.ModeCloudflare {
		return v.a.OAuth.Verify(ctx, token)
	}
	claims, err := v.cf.Verify(ctx, token, mode.CFTeamDomain, mode.MCPAudience)
	if err != nil {
		return authz.Principal{}, oauth.ErrInvalidToken
	}
	u, err := v.a.Auth.GetUserByEmail(ctx, claims.Email)
	if errors.Is(err, auth.ErrNotFound) {
		v.logRefused(ctx, claims.Email)
		return authz.Principal{}, oauth.ErrInvalidToken
	}
	if err != nil {
		return authz.Principal{}, err
	}
	p, err := v.a.Auth.PrincipalFor(ctx, u.ID)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		v.logRefused(ctx, claims.Email)
		return authz.Principal{}, oauth.ErrInvalidToken
	}
	if err == nil {
		v.noteUse(ctx, u.ID, u.LastSeenAt)
	}
	return p, err
}

func (v *mcpVerifier) addr(ctx context.Context) string {
	ip, _ := ctx.Value(mcpAddrKey{}).(string)
	return ip
}

// noteUse records that Claude came through the gateway for a person. It runs on
// its own, so that a busy or failing database never delays or fails the request;
// one at a time for each person, so that a busy one does not pile them up.
func (v *mcpVerifier) noteUse(ctx context.Context, userID, lastSeen int64) {
	if _, busy := v.writing.LoadOrStore(userID, true); busy {
		return
	}
	now, ip := v.a.now(), v.addr(ctx)
	ctx = context.WithoutCancel(ctx)
	v.writes.Add(1)
	go func() {
		defer v.writes.Done()
		defer v.writing.Delete(userID)
		// Connecting Claude is a visit too; at most hourly.
		if now.Sub(time.Unix(lastSeen, 0)) >= time.Hour {
			if err := v.a.Auth.Seen(ctx, userID, now); err != nil {
				slog.Error("app: note last seen", "err", err)
			}
		}
		if err := v.recordUse(ctx, userID, ip, now); err != nil {
			slog.Error("app: note Claude's use", "err", err)
		}
	}()
}

// recordUse notes a use, at most every claudeUsedEvery, and logs the person's first.
func (v *mcpVerifier) recordUse(ctx context.Context, userID int64, ip string, now time.Time) error {
	var last int64
	err := v.a.DB.R.QueryRowContext(ctx, `SELECT last_used FROM claude_use WHERE user_id = ?`, userID).Scan(&last)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case now.Sub(time.Unix(last, 0)) < claudeUsedEvery:
		return nil
	}
	return v.a.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO claude_use (user_id, since, last_used) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, userID, now.Unix(), now.Unix())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		switch {
		case err != nil:
			return err
		case n == 1:
			return v.log.WriteTx(ctx, tx, seclog.ClaudeConnected, &userID, ip, map[string]any{"via": "cloudflare"})
		}
		_, err = tx.ExecContext(ctx, `UPDATE claude_use SET last_used = ? WHERE user_id = ?`, now.Unix(), userID)
		return err
	})
}

// logRefused records a signed-in Access identity that Archive has no user for
// (or has disabled), once an hour per email.
func (v *mcpVerifier) logRefused(ctx context.Context, email string) {
	if v.log == nil {
		return
	}
	email = strings.ToLower(email)
	now := v.a.now()
	v.mu.Lock()
	if last, ok := v.refused[email]; ok && now.Sub(last) < refusedLogEvery {
		v.mu.Unlock()
		return
	}
	if v.refused == nil || len(v.refused) >= maxSeenTokens {
		v.refused = map[string]time.Time{}
	}
	v.refused[email] = now
	v.mu.Unlock()
	_ = v.log.Write(context.WithoutCancel(ctx), seclog.SignInFailed, nil, v.addr(ctx), map[string]any{"via": "claude", "email": email})
}

func (v *mcpVerifier) Challenge(ctx context.Context) string {
	if mode, err := v.a.Settings.SignIn(ctx); err == nil && mode.Mode == settings.ModeCloudflare {
		return "Bearer"
	}
	return v.a.OAuth.Challenge(ctx)
}

// rerunner adapts the pipeline's bulk rerun to one document.
type rerunner struct{ p *pipeline.Pipeline }

func (r rerunner) Rerun(ctx context.Context, p authz.Principal, id int64, what string) error {
	n, busy, err := r.p.Rerun(ctx, p, []int64{id}, what, 1)
	switch {
	case err != nil:
		return err
	case busy > 0:
		return pipeline.ErrBusy
	case n == 0:
		return store.ErrNotFound
	}
	return nil
}

// activityCount counts the documents waiting for the person to settle them.
func (a *App) activityCount(ctx context.Context, p authz.Principal) (int, error) {
	if !p.Has(authz.Edit) {
		return 0, nil
	}
	_, needsLook, err := a.Store.ArrivalCounts(ctx, p)
	if errors.Is(err, store.ErrForbidden) {
		return 0, nil
	}
	return needsLook, err
}

// warnings lists the health warnings, for people who manage settings.
func (a *App) warnings(_ context.Context, p authz.Principal) []api.HealthPart {
	if !p.Admin() {
		return nil
	}
	var out []api.HealthPart
	for _, s := range a.Health.Warnings() {
		out = append(out, api.HealthPart{Key: s.Part, Title: web.WarningTitle(s.Part), State: "bad", Summary: s.Message, Explain: health.Explanation(s.Part, s.Fault), Fault: s.Fault, Link: web.WarningLink(s.Part)})
	}
	return out
}

// Run starts the job workers, the inbox poller, the confirmation sender, the check for second scans
// and the nightly maintenance, and returns when ctx ends and running jobs have returned.
func (a *App) Run(ctx context.Context) error {
	if err := a.Pipeline.Resume(ctx); err != nil {
		slog.Error("could not resume processing", "err", err)
	}
	var wg sync.WaitGroup
	// The check of the papers already here goes by their second hashes.
	copyCheck := func(ctx context.Context) {
		a.Ingest.FillStamps(ctx)
		a.Copies.Run(ctx)
	}
	for _, run := range []func(context.Context){a.Mail.Run, a.Confirm.Run, a.Maintenance.Run, a.reindexStale, a.Pipeline.Fill, a.reprocess.Run, a.checkRules, copyCheck} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run(ctx)
		}()
	}
	err := a.runner.Run(ctx)
	wg.Wait()
	return err
}

// reindexStale brings the search index of older documents up to date. What an
// earlier stop left is carried on at the next start.
func (a *App) reindexStale(ctx context.Context) {
	if err := a.Store.ReindexStale(ctx); err != nil && ctx.Err() == nil {
		slog.Error("could not update the search index", "err", err)
	}
}

// flushWait bounds the last write of the security log: it comes after the
// requests have drained, within what is left of the stop grace.
const flushWait = time.Second

// Close ends the unlocking still at work, writes what the security log still
// counts, stops pdfium and closes the database. Stop Run first.
func (a *App) Close() error {
	a.stop()
	a.unlocks.Wait()
	a.mcpAuth.writes.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), flushWait)
	defer cancel()
	if err := a.seclog.Flush(ctx); err != nil {
		slog.Warn("app: write security log", "err", err)
	}
	return errors.Join(a.PDF.Close(), a.DB.Close())
}

// SetupLink returns the one-time link that creates the first admin, or "" once
// a user exists.
func (a *App) SetupLink(ctx context.Context, cfg Config) (string, error) {
	tok, created, err := a.Auth.EnsureSetupLink(ctx)
	if err != nil || !created {
		return "", err
	}
	return linkBase(ctx, a.Settings, cfg.Addr) + "/#/setup/" + tok, nil
}

// Recover issues a fresh one-time admin link for the install in cfg and returns
// its address, and whether that admin had to be given full access because nobody
// held it. It opens its own connection, so it works while the server runs
// against the same data folder.
func Recover(ctx context.Context, cfg Config) (link string, restored bool, err error) {
	dbPath := filepath.Join(cfg.Data, "archive.db")
	if _, err := os.Stat(dbPath); err != nil {
		return "", false, fmt.Errorf("no archive in %s: %w", cfg.Data, err)
	}
	d, err := db.Open(ctx, dbPath)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = d.Close() }()
	base := ""
	if cfg.Base != "" {
		u, err := url.Parse(cfg.Base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", false, fmt.Errorf("base %q is not an absolute http(s) URL", cfg.Base)
		}
		base = strings.TrimRight(cfg.Base, "/")
	}
	svc := &auth.Service{DB: d}
	restored, err = svc.RestoreFullAccess(ctx)
	var tok string
	if err == nil {
		tok, err = svc.IssueRecovery(ctx)
	}
	if errors.Is(err, auth.ErrNotFound) {
		return "", false, errors.New("no admin exists yet: open the setup link from the server log")
	}
	if err != nil {
		return "", false, err
	}
	_ = seclog.New(d).Write(ctx, seclog.RecoveryLink, nil, "", map[string]any{"actor": "system/CLI"})
	if base == "" {
		base = linkBase(ctx, settings.New(d), cfg.Addr)
	}
	return base + "/#/recover/" + tok, restored, nil
}

// linkBase is the public URL, else the local listen address.
func linkBase(ctx context.Context, s *settings.Store, addr string) string {
	if u, err := s.PublicURL(ctx); err == nil && strings.TrimSpace(u) != "" {
		return strings.TrimRight(u, "/")
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		port = "8080"
	}
	return "http://localhost:" + port
}

// searchFunc adapts the keyword ranking to the store's hook.
func searchFunc(d *db.DB) store.SearchFunc {
	return func(ctx context.Context, p authz.Principal, q string, f query.Filter) ([]int64, error) {
		f.Q = q
		return search.Rank(ctx, d.R, p, f)
	}
}

// snippetFunc adapts the helpful lines of a search to the store's hook.
func snippetFunc(d *db.DB) store.SnippetFunc {
	return func(ctx context.Context, q string, ids []int64) ([]store.Hit, error) {
		found, err := search.Lines(ctx, d.R, q, ids)
		if err != nil {
			return nil, err
		}
		out := make([]store.Hit, 0, len(found))
		for _, h := range found {
			hit := store.Hit{DocumentID: h.DocID, Page: h.Page, Text: h.Text, Ranges: h.Ranges}
			if h.More != nil {
				hit.More = &api.Line{Text: h.More.Text, Ranges: h.More.Ranges}
			}
			out = append(out, hit)
		}
		return out, nil
	}
}

// ruleClient is what an attribute's rule is checked with: the model that files,
// and no client while none is set up.
func ruleClient(st *settings.Store, clients func(context.Context, string) (*ai.Client, error)) func(context.Context) (*ai.Client, string, error) {
	return func(ctx context.Context) (*ai.Client, string, error) {
		cfg, err := st.AI(ctx)
		if err != nil || cfg.Classify.Provider == "" || cfg.Classify.Model == "" {
			return nil, "", err
		}
		c, err := clients(ctx, cfg.Classify.Provider)
		if errors.Is(err, pipeline.ErrNoKey) {
			return nil, "", nil
		}
		return c, cfg.Classify.Model, err
	}
}

// ensureDefaultCollection gives a new install the collection uploads go to.
func ensureDefaultCollection(ctx context.Context, d *db.DB) error {
	return d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO collections (name, is_default)
			SELECT 'Documents', 1 WHERE NOT EXISTS (SELECT 1 FROM collections WHERE is_default = 1)`)
		return err
	})
}
