// Package settings stores the app's settings as JSON values in the database.
// Secrets (API keys, passwords, the SES secret key) never go here; see
// internal/secrets.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/secrets"
)

// Setting keys.
const (
	KeyPublicURL      = "public_url"
	KeySignIn         = "signin"
	KeyTrustedProxies = "trusted_proxies"
	KeyAI             = "ai"
	KeyAIModelNames   = "ai_model_names"
	KeyMail           = "mail"
	KeyConfirmations  = "confirmations"
)

// Store reads and writes settings.
type Store struct {
	DB *db.DB
	// OnChange, if set, is called after a value is saved, with the key only.
	// It is for the security log; it must not fail the write.
	OnChange func(ctx context.Context, key string)
}

// New returns a Store over d.
func New(d *db.DB) *Store { return &Store{DB: d} }

// Get decodes the value of key into v. It reports false, leaving v alone, when
// the key has never been set.
func (s *Store) Get(ctx context.Context, key string, v any) (bool, error) {
	var raw string
	err := s.DB.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

// Put saves v as the value of key.
func (s *Store) Put(ctx context.Context, key string, v any) error {
	return s.Change(ctx, func() (map[string]any, error) { return map[string]any{key: v}, nil })
}

// Change saves what judge returns while nothing else can write, so what it judged
// still holds when the values are saved. judge must neither write nor use the network.
func (s *Store) Change(ctx context.Context, judge func() (map[string]any, error)) error {
	return s.ChangeWith(ctx, func(*sql.Tx) (map[string]any, error) { return judge() })
}

// ChangeWith is Change for a judge that also writes what belongs with the
// values, in the same transaction.
func (s *Store) ChangeWith(ctx context.Context, judge func(*sql.Tx) (map[string]any, error)) error {
	var values map[string]any
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if values, err = judge(tx); err != nil {
			return err
		}
		for key, v := range values {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b)); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && s.OnChange != nil {
		for key := range values {
			s.OnChange(ctx, key)
		}
	}
	return err
}

// Origin is the scheme, host and port of an address as a browser writes them in
// an Origin header, which leaves out a default port; "" when it names none.
func Origin(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch u.Scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}
	return u.Scheme + "://" + host
}

// SignIn modes.
const (
	ModeCloudflare = "cloudflare"
	ModeDirect     = "direct"
)

// SignIn says how people prove who they are.
type SignIn struct {
	Mode         string `json:"mode"`
	CFTeamDomain string `json:"cf_team_domain"`
	WebAudience  string `json:"web_audience"`
	MCPAudience  string `json:"mcp_audience"`
	// Passkeys and PasswordCode say which own-mode methods may sign in;
	// SessionDays is how long an idle session lasts.
	Passkeys     bool `json:"passkeys"`
	PasswordCode bool `json:"password_code"`
	SessionDays  int  `json:"session_days"`
	// AllowLoopbackRedirects lets a Claude client on the same machine as its
	// browser (such as Claude Code) sign in; off, only the listed callbacks work.
	AllowLoopbackRedirects bool `json:"allow_loopback_redirects"`
}

// TrustedProxies says which peers may state the client address, and in which
// header. Empty CIDRs means the remote address is used as is.
type TrustedProxies struct {
	CIDRs  []string `json:"cidrs"`
	Header string   `json:"header"`
}

// AIChoice is the provider and model for one job.
type AIChoice struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// AI chooses a provider and model per job.
type AI struct {
	OCR      AIChoice `json:"ocr"`
	Classify AIChoice `json:"classify"`
	Embed    AIChoice `json:"embed"`
}

// The kinds of inbox. An empty Kind means KindIMAP.
const (
	KindIMAP = "imap"
	KindSES  = "ses"
)

// Mail holds the non-secret mail settings, of both kinds of inbox: saving one
// kind keeps the fields of the other.
type Mail struct {
	Host                 string   `json:"host"`
	Port                 int      `json:"port"`
	Security             string   `json:"security"` // "tls", "starttls" or "none"
	Username             string   `json:"username"`
	AcceptAddresses      []string `json:"accept_addresses"` // the mailbox's as saved; from Store.Mail, those of the kind in use
	ReadFolder           string   `json:"read_folder"`
	ProcessedFolder      string   `json:"processed_folder"`
	IntervalMinutes      int      `json:"interval_minutes"`
	RequireAuthenticated bool     `json:"require_authenticated"`
	TrustedAuthservID    string   `json:"trusted_authserv_id"`
	Kind                 string   `json:"kind"`
	SESRegion            string   `json:"ses_region"`
	SESBucket            string   `json:"ses_bucket"`
	SESFolder            string   `json:"ses_folder"`
	SESAccessKeyID       string   `json:"ses_access_key_id"`
	// SESAcceptAddresses is nil while never saved.
	SESAcceptAddresses []string `json:"ses_accept_addresses"`
}

// ByKind returns the addresses each kind of inbox accepts, of settings as saved.
func (m Mail) ByKind() (mailbox, amazon []string) {
	switch {
	case m.SESAcceptAddresses != nil || !m.IsSES():
		return m.AcceptAddresses, m.SESAcceptAddresses
	// Saved when both kinds shared one list: with no server named, it was Amazon's alone.
	case m.Host == "":
		return nil, m.AcceptAddresses
	}
	return m.AcceptAddresses, m.AcceptAddresses
}

// PublicURL returns the public URL, or "" when unset.
func (s *Store) PublicURL(ctx context.Context) (string, error) {
	var u string
	_, err := s.Get(ctx, KeyPublicURL, &u)
	return u, err
}

// SignIn returns the sign-in settings; unset means direct mode with both
// methods on. Defaults apply to any key not stored.
func (s *Store) SignIn(ctx context.Context) (SignIn, error) {
	v := SignIn{Mode: ModeDirect, Passkeys: true, PasswordCode: true, SessionDays: int(limits.SessionTTL / (24 * time.Hour))}
	_, err := s.Get(ctx, KeySignIn, &v)
	return v, err
}

// TrustedProxies returns the trusted-proxy settings; unset means none.
func (s *Store) TrustedProxies(ctx context.Context) (TrustedProxies, error) {
	var v TrustedProxies
	_, err := s.Get(ctx, KeyTrustedProxies, &v)
	return v, err
}

// AI returns the AI settings.
func (s *Store) AI(ctx context.Context) (AI, error) {
	var v AI
	_, err := s.Get(ctx, KeyAI, &v)
	return v, err
}

// AIModelNames are what providers called their models when last listed, by
// "provider/model". They are only for showing a model by.
type AIModelNames map[string]string

// AIModelNames returns the names kept.
func (s *Store) AIModelNames(ctx context.Context) (AIModelNames, error) {
	v := AIModelNames{}
	_, err := s.Get(ctx, KeyAIModelNames, &v)
	return v, err
}

// KeepAIModelNames adds names to those kept, and writes nothing when all are
// there already.
func (s *Store) KeepAIModelNames(ctx context.Context, names AIModelNames) error {
	have, err := s.AIModelNames(ctx)
	if err != nil {
		return err
	}
	news := false
	for model, name := range names {
		news = news || have[model] != name
	}
	if !news {
		return nil
	}
	return s.Change(ctx, func() (map[string]any, error) {
		now, err := s.AIModelNames(ctx)
		maps.Copy(now, names)
		return map[string]any{KeyAIModelNames: now}, err
	})
}

// Mail returns the mail settings as the inbox in use goes by them. Settings
// that are to be saved again start from SavedMail instead.
func (s *Store) Mail(ctx context.Context) (Mail, error) {
	v, err := s.SavedMail(ctx)
	if _, amazon := v.ByKind(); v.IsSES() {
		v.AcceptAddresses = amazon
	}
	return v, err
}

// SavedMail returns the mail settings as saved, with the defaults filled in.
// Defaults apply only when the key is unset, so an admin can turn the sender
// check off.
func (s *Store) SavedMail(ctx context.Context) (Mail, error) {
	v := Mail{RequireAuthenticated: true}
	if _, err := s.Get(ctx, KeyMail, &v); err != nil {
		return v, err
	}
	if v.IntervalMinutes <= 0 {
		v.IntervalMinutes = 10
	}
	return v, nil
}

// ErrBadPublicURL says an address cannot be used as the public address.
var ErrBadPublicURL = errors.New("the public address must be like https://archive.example.com, with no path (plain http only for localhost)")

// NormalizePublicURL checks an address typed by a person and returns it
// without a trailing slash: an absolute http(s) origin, no path, query or
// credentials, and plain http only for localhost, 127.0.0.1 or [::1].
func NormalizePublicURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.ForceQuery || (u.Path != "" && u.Path != "/") {
		return "", ErrBadPublicURL
	}
	switch u.Scheme {
	case "https":
	case "http":
		if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return "", ErrBadPublicURL
		}
	default:
		return "", ErrBadPublicURL
	}
	return u.Scheme + "://" + u.Host, nil
}

// IsSES reports whether mail is read from an Amazon SES bucket.
func (m Mail) IsSES() bool { return m.Kind == KindSES }

// SetUp reports whether enough is filled in to name an inbox of m's kind.
func (m Mail) SetUp() bool {
	if m.IsSES() {
		return m.SESRegion != "" && m.SESBucket != "" && m.SESAccessKeyID != ""
	}
	return m.Host != ""
}

// Secret names the secret m's kind of inbox uses and the host it is saved for,
// so that another server, region or bucket is never sent it.
func (m Mail) Secret() (name, host string) {
	if m.IsSES() {
		return secrets.SESSecretKey, m.SESRegion + "/" + m.SESBucket
	}
	return secrets.MailPassword, m.Host
}

// Confirmations says whether Archive emails what became of a message, and
// through which sending server.
type Confirmations struct {
	On       bool   `json:"on"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"` // "tls", "starttls" or "none"
	Username string `json:"username"`
	From     string `json:"from"`
}

// Confirmations returns the confirmation settings; unset means off.
func (s *Store) Confirmations(ctx context.Context) (Confirmations, error) {
	var v Confirmations
	_, err := s.Get(ctx, KeyConfirmations, &v)
	return v, err
}

// ConfirmationsReady also returns the public address the emails link to. ok is
// true when confirmations are on and have a server, a sender and that address.
func (s *Store) ConfirmationsReady(ctx context.Context) (cfg Confirmations, public string, ok bool, err error) {
	if cfg, err = s.Confirmations(ctx); err != nil {
		return cfg, "", false, err
	}
	if public, err = s.PublicURL(ctx); err != nil {
		return cfg, "", false, err
	}
	return cfg, public, cfg.On && cfg.Host != "" && cfg.From != "" && public != "", nil
}
