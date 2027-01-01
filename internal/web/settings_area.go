package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/maintenance"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// MailAdmin is the part of the mail service the mail settings routes use.
type MailAdmin interface {
	Test(ctx context.Context) error
	TestConfig(ctx context.Context, cfg settings.Mail, password *string) (note string, err error)
	Status(ctx context.Context) (mail.Status, error)
	Trigger()
}

// ConfirmAdmin is the part of the confirmation service the settings routes use.
type ConfirmAdmin interface {
	Test(ctx context.Context, cfg settings.Confirmations, password *string, to string) error
	Problem(ctx context.Context) (message string, at time.Time, err error)
	Retry(ctx context.Context) error
}

// ClaudeClients is the part of the OAuth server the settings routes use.
type ClaudeClients interface {
	Clients(ctx context.Context) ([]oauth.Client, error)
	RevokeClient(ctx context.Context, id int64) error
	RevokeUserClient(ctx context.Context, clientRowID, userID int64) error
	RevokeAll(ctx context.Context) error
}

// SettingsDeps is what the settings routes need. Log, Health, Verifier, NewAI,
// Restart, Reindex and Unlock are optional.
type SettingsDeps struct {
	DB       *db.DB
	Auth     *auth.Service
	Store    *settings.Store
	Secrets  *secrets.Store
	Taxonomy *taxonomy.Service
	// Attributes changes the attributes themselves.
	Attributes *attrchange.Service
	// Reprocess goes through filed documents again.
	Reprocess *reprocess.Service
	Mail      MailAdmin
	Confirm   ConfirmAdmin
	// Maintenance reports the last nightly run; nil means none is known.
	Maintenance interface {
		Last(ctx context.Context) (maintenance.Result, bool, error)
	}
	OAuth ClaudeClients
	// Unlock keeps each person's passwords for locked PDFs; nil means none are.
	Unlock Unlocker
	Log    *seclog.Log
	Health *health.Registry
	// NewAI builds a provider client; nil means ai.New.
	NewAI func(p ai.Provider, key string) *ai.Client
	// Restart starts again the documents that stopped for a provider's key or account.
	Restart func(ctx context.Context, p ai.Provider)
	// Reindex reports the meaning-search rebuild; nil means idle.
	Reindex func(ctx context.Context) (running bool, percent int)
	Now     func() time.Time
	// Verifier checks gateway tokens; nil means none is trusted.
	Verifier Verifier
	// Stopping is done when the program stops; nil means never.
	Stopping context.Context
	// RuleLookDelay is how long after a start or a wake the rules are looked
	// through unasked; zero means 10 seconds.
	RuleLookDelay time.Duration
	// Paused reports whether calls to a provider wait out a pause it asked for;
	// nil means never.
	Paused func(provider string) bool
	rules  *ruleSignals
}

type settingsAPI struct{ SettingsDeps }

// Settings is the settings routes and the rule checks that go on by themselves,
// which share one list of the checks now running.
type Settings struct {
	advice *ruleAdvice
	offers *ruleOffers
}

// NewSettings builds both from d.
func NewSettings(d SettingsDeps) *Settings {
	d.rules = &ruleSignals{wake: make(chan struct{}, 1)}
	advice := &ruleAdvice{settingsAPI: &settingsAPI{d}, flights: map[ruleKey]*ruleFlight{}, timeout: ruleCheckTimeout}
	return &Settings{advice, &ruleOffers{settingsAPI: advice.settingsAPI, advice: advice}}
}

// SettingsArea registers the settings routes alone.
func SettingsArea(d SettingsDeps) Area { return NewSettings(d).Area() }

// Area registers the settings routes. Settings need manage_settings, users and
// groups need manage_users, and one's own Claude and passwords need neither.
func (set *Settings) Area() Area {
	advice := set.advice
	s := advice.settingsAPI
	return func(r *Registry) {
		const ms, mu = authz.ManageSettings, authz.ManageUsers
		// A recovery session exists to regain access, which may mean fixing the sign-in mode.
		r.HandleRecovery("GET", "/api/settings/signin", ms, s.getSignin)
		r.HandleRecovery("PUT", "/api/settings/signin", ms, s.putSignin)
		r.HandleRecovery("POST", "/api/settings/signin/test", ms, s.testSignin)

		r.Handle("GET", "/api/users", mu, s.listUsers)
		r.Handle("POST", "/api/users", mu, s.createUser)
		r.Handle("PATCH", "/api/users/{id}", mu, s.updateUser)
		r.Handle("DELETE", "/api/users/{id}", mu, s.deleteUser)
		r.Handle("POST", "/api/users/{id}/passkey-link", mu, s.passkeyLink)
		r.Handle("GET", "/api/groups", mu, s.listGroups)
		r.Handle("POST", "/api/groups", mu, s.createGroup)
		r.Handle("PATCH", "/api/groups/{id}", mu, s.updateGroup)
		r.Handle("DELETE", "/api/groups/{id}", mu, s.deleteGroup)
		r.Handle("GET", "/api/invites", mu, s.listInvites)
		r.Handle("POST", "/api/invites", mu, s.invite)
		r.Handle("DELETE", "/api/invites/{id}", mu, s.cancelInvite)
		r.Handle("POST", "/api/invites/{id}/renew", mu, s.renewInvite)

		r.Handle("GET", "/api/settings/ai", ms, s.getAI)
		r.Handle("PUT", "/api/settings/ai", ms, s.putAI)
		r.Handle("POST", "/api/settings/ai/test", ms, s.testAI)
		r.Handle("POST", "/api/settings/ai/try", ms, s.tryAI)
		r.Handle("GET", "/api/ai/models", ms, s.models)

		r.Handle("GET", "/api/rules", ms, s.getRules)
		r.Handle("PUT", "/api/rules", ms, s.putRules)
		// Its handler asks for View or manage_settings: a settings manager need not see documents.
		r.Handle("GET", "/api/collections", 0, s.getCollections)
		r.Handle("PUT", "/api/collections", ms, s.putCollections)
		r.Handle("GET", "/api/collection-rules", ms, s.getCollectionRules)
		r.Handle("PUT", "/api/collection-rules", ms, s.putCollectionRules)

		r.Handle("GET", "/api/rule-advice", ms, advice.list)
		r.Handle("POST", "/api/rule-advice/check", ms, advice.check)
		r.Handle("POST", "/api/rule-advice/keep", ms, advice.keep)
		r.Handle("POST", "/api/rule-advice/keep-both", ms, advice.keepBoth)
		r.Handle("POST", "/api/rule-advice/answer", ms, advice.answerPair)
		s.attributeRoutes(r, advice)
		s.reprocessRoutes(r)
		r.Handle("POST", "/api/rules/add", ms, s.addRule)
		asks := &ruleRequests{settingsAPI: s, advice: advice, flights: map[string]*requestFlight{}}
		r.Handle("POST", "/api/rule-request", ms, asks.request)
		set.offers.routes(r)

		r.Handle("GET", "/api/settings/mail", ms, s.getMail)
		r.Handle("PUT", "/api/settings/mail", ms, s.putMail)
		r.Handle("POST", "/api/settings/mail/test", ms, s.testMail)
		r.Handle("POST", "/api/settings/mail/poll", ms, s.pollMail)

		r.Handle("GET", "/api/settings/letter", ms, s.lastLetter)
		r.Handle("GET", "/api/attributes/examples", ms, s.attributeExamples)

		r.Handle("GET", "/api/settings/confirmations", ms, s.getConfirmations)
		r.Handle("PUT", "/api/settings/confirmations", ms, s.putConfirmations)
		r.Handle("POST", "/api/settings/confirmations/test", ms, s.testConfirmations)

		r.Handle("GET", "/api/taxonomy/{kind}", ms, s.listTaxonomy)
		r.Handle("GET", "/api/taxonomy/{kind}/{id}/impact", ms, s.impact)
		r.Handle("POST", "/api/taxonomy/{kind}/{id}/rename", ms, s.rename)
		r.Handle("POST", "/api/taxonomy/{kind}/{id}/merge", ms, s.merge)
		r.Handle("DELETE", "/api/taxonomy/{kind}/{id}", ms, s.deleteValue)
		r.Handle("POST", "/api/taxonomy/{kind}/impact", ms, s.impactAll)
		r.Handle("POST", "/api/taxonomy/{kind}/merge", ms, s.mergeAll)
		r.Handle("POST", "/api/taxonomy/{kind}/delete", ms, s.deleteAll)
		r.Handle("POST", "/api/taxonomy/{kind}/{id}/names", ms, s.addName)
		r.Handle("DELETE", "/api/taxonomy/{kind}/{id}/names", ms, s.removeName)
		r.Handle("POST", "/api/taxonomy/{kind}/{id}/ids", ms, s.addID)
		r.Handle("DELETE", "/api/taxonomy/{kind}/{id}/ids", ms, s.removeID)
		r.Handle("POST", "/api/taxonomy/{kind}/{id}/own-name", ms, s.ownName)

		r.Handle("GET", "/api/settings/proxies", ms, s.getProxies)
		r.Handle("PUT", "/api/settings/proxies", ms, s.putProxies)
		r.Handle("GET", "/api/settings/maintenance", ms, s.getMaintenance)

		r.Handle("GET", "/api/connector", ms, s.connector)
		r.Handle("DELETE", "/api/connector/clients/{id}", ms, s.revokeClient)
		r.Handle("DELETE", "/api/connector/clients/{id}/users/{user}", ms, s.revokeUserClient)
		// Everyone's own connections, so no permission is asked.
		r.Handle("GET", "/api/me/claude", 0, s.myClaude)
		r.Handle("DELETE", "/api/me/claude/{id}", 0, s.disconnectMyClaude)
		r.Handle("GET", "/api/me/pdf-passwords", 0, s.myPDFPasswords)
		r.Handle("DELETE", "/api/me/pdf-passwords/{id}", 0, s.forgetPDFPassword)
		r.Handle("GET", "/api/security-log", ms, s.securityLog)
		r.Handle("GET", "/api/health", ms, s.health)
	}
}

// apiErr is a refusal with its own status and a message safe to show.
type apiErr struct {
	status int
	msg    string
}

func (e *apiErr) Error() string { return e.msg }

func settingsBad(msg string) error      { return &apiErr{http.StatusBadRequest, msg} }
func settingsConflict(msg string) error { return &apiErr{http.StatusConflict, msg} }

// fail answers for err, naming the cases settings code raises.
func settingsFail(w http.ResponseWriter, err error) {
	var ae *apiErr
	var ends errNewSignIn
	var worded interface{ Text() string } // a refusal that carries its own sentence
	switch {
	case errors.As(err, &worded):
		Error(w, http.StatusConflict, worded.Text())
	case errors.Is(err, taxonomy.ErrLastID):
		Error(w, http.StatusConflict, taxonomy.LastIDText)
	case errors.Is(err, taxonomy.ErrNameUnusable):
		Error(w, http.StatusBadRequest, taxonomy.NameUnusableText)
	case errors.As(err, &ends):
		JSON(w, http.StatusConflict, map[string]any{"error": ends.msg, "new_sign_in": true})
	case errors.Is(err, errStale):
		JSON(w, errStale.status, map[string]any{"error": errStale.msg, "stale": true})
	case errors.As(err, &ae):
		Error(w, ae.status, ae.msg)
	case errors.Is(err, auth.ErrLastAdmin), errors.Is(err, auth.ErrFullAccess):
		Error(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrNoSession):
		Error(w, http.StatusUnauthorized, "sign in required")
	case errors.Is(err, auth.ErrNotFound), errors.Is(err, mail.ErrNotFound), errors.Is(err, taxonomy.ErrBadKind):
		Error(w, http.StatusNotFound, "not found")
	case errors.Is(err, taxonomy.ErrBadName):
		Error(w, http.StatusBadRequest, "invalid name")
	case errors.Is(err, taxonomy.ErrForbidden):
		Error(w, http.StatusForbidden, "forbidden")
	default:
		Fail(w, err)
	}
}

// settingsMaxBody caps a settings request body.
const settingsMaxBody = 1 << 20

func settingsDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsMaxBody)).Decode(v); err != nil {
		Error(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

func settingsID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, store.ErrNotFound
	}
	return id, nil
}

func settingsTime(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

func (s *settingsAPI) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// audit writes a security-log line, also for a request that has ended since the
// change was saved; detail must hold no secrets.
func (s *settingsAPI) audit(r *http.Request, kind string, detail map[string]any) {
	if s.Log == nil {
		return
	}
	var uid *int64
	if p, ok := PrincipalFrom(r.Context()); ok {
		uid = &p.UserID
	}
	if err := s.Log.Write(context.WithoutCancel(r.Context()), kind, uid, ClientIP(r.Context()), detail); err != nil {
		slog.Error("web: write security log", "err", err)
	}
}

// healthDetail is the raw detail of a part's last failure, for its own settings page.
func (s *settingsAPI) healthDetail(part string) string {
	if s.Health == nil {
		return ""
	}
	for _, st := range s.Health.Snapshot() {
		if st.Part == part {
			return st.Detail
		}
	}
	return ""
}

func (s *settingsAPI) publicURL(ctx context.Context) string {
	u, _ := s.Store.PublicURL(ctx)
	return strings.TrimRight(u, "/")
}

// collectionsExist reports whether every id is a collection.
func (s *settingsAPI) collectionsExist(ctx context.Context, ids []int64) (bool, error) {
	for _, id := range ids {
		var n int
		if err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM collections WHERE id = ?`, id).Scan(&n); err != nil {
			return false, err
		}
		if n == 0 {
			return false, nil
		}
	}
	return true, nil
}

func (s *settingsAPI) userName(ctx context.Context, id int64) string {
	u, err := s.Auth.GetUser(ctx, id)
	if err != nil {
		return ""
	}
	return u.Name
}
