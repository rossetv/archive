// Package passkey registers and verifies WebAuthn passkeys: sign-in with a
// discoverable credential, and single-use step-up grants for destructive
// actions. Ceremony state lives in the database, never with the client.
package passkey

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

var (
	ErrNoPublicURL   = errors.New("the public URL is not set")
	ErrNotAuthorized = errors.New("not authorized to add a passkey")
	ErrCeremony      = errors.New("unknown or expired passkey ceremony")
	ErrVerify        = errors.New("passkey could not be verified")
	ErrNoPasskey     = errors.New("no passkey is registered")
	ErrNotFound      = errors.New("not found")
	ErrExists        = errors.New("passkey is already registered")
	ErrAction        = errors.New("unknown step-up action")
	ErrGrant         = errors.New("invalid or used step-up grant")
)

const (
	ActionEmptyTrash = "empty_trash"
	ActionAddPasskey = "add_passkey"
	// ActionRemovePasskey, ActionResetCode and ActionChangePassword unlock changes to a person's own sign-in.
	ActionRemovePasskey  = "remove_passkey"
	ActionResetCode      = "reset_code"
	ActionChangePassword = "change_password"
	ActionDeletePrefix   = "delete_forever:"

	// ceremonyTTL is how long a begun ceremony waits for its finish call.
	ceremonyTTL = limits.PasskeyCeremonyTTL
	maxNameLen  = 80

	kindRegister = "register"
	kindLogin    = "login"
	kindStepUp   = "stepup"
)

// Service is the entry point to passkeys.
type Service struct {
	DB   *db.DB
	Auth *auth.Service
	// PublicURL returns the configured public URL; the relying party id and
	// origin come from it.
	PublicURL func(ctx context.Context) (string, error)
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Passkey is a registered credential as shown to its owner.
type Passkey struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
	LastUsed  int64  `json:"last_used"` // zero when never used
	// OtherAddress marks a passkey made for another host name than the public one.
	OtherAddress bool `json:"other_address,omitempty"`
}

// Authorization is the proof that lets a user start adding a passkey. With no
// passkey yet: Fresh (a sign-in within the last few minutes, decided by the
// caller from the session or the Access token) or a one-time passkey link.
// With one already: a step-up grant for ActionAddPasskey (Grant and Nonce).
type Authorization struct {
	Fresh bool
	// Recovery is set for a session made from a recovery link, which is proof enough on its own.
	Recovery  bool
	LinkToken string
	Grant     string
	Nonce     string
	// SessionID is the session that asks, 0 for none. It must still be there at the finish.
	SessionID int64
}

func (s *Service) webauthn(ctx context.Context) (*webauthn.WebAuthn, error) {
	raw, err := s.PublicURL(ctx)
	if err != nil {
		return nil, err
	}
	return at(raw)
}

// Works reports whether passkeys can be made and used at the address.
func Works(address string) bool {
	_, err := at(address)
	return err == nil
}

// at is the relying party of a public address.
func at(raw string) (*webauthn.WebAuthn, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, ErrNoPublicURL
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "Archive",
		RPOrigins:     []string{settings.Origin(raw)},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errHost, err)
	}
	return wa, nil
}

// errHost marks a public address that no passkey can be made for, such as an IP.
var errHost = errors.New("passkeys do not work at this address")

// waUser adapts a user row and its passkeys to webauthn.User.
type waUser struct {
	id       int64
	email    string
	name     string
	disabled bool
	creds    []webauthn.Credential
	rowIDs   map[string]int64 // credential id -> passkeys.id
	hosts    []string         // of creds, '' when unknown
}

// worksAt says whether any of the user's passkeys can be used at host.
func (u *waUser) worksAt(host string) bool {
	host = strings.ToLower(host)
	return slices.ContainsFunc(u.hosts, func(h string) bool { return h == "" || h == host })
}

func userHandle(id int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(id)) }

func (u *waUser) WebAuthnID() []byte                         { return userHandle(u.id) }
func (u *waUser) WebAuthnName() string                       { return u.email }
func (u *waUser) WebAuthnDisplayName() string                { return u.name }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Service) loadUser(ctx context.Context, id int64) (*waUser, error) {
	u := &waUser{id: id, rowIDs: map[string]int64{}}
	err := s.DB.R.QueryRowContext(ctx, `SELECT email, name, disabled FROM users WHERE id = ?`, id).Scan(&u.email, &u.name, &u.disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, credential_id, public_key, sign_count, flags, aaguid, transports, host FROM passkeys WHERE user_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			rowID, count, flags int64
			c                   webauthn.Credential
			transports, host    string
		)
		if err := rows.Scan(&rowID, &c.ID, &c.PublicKey, &count, &flags, &c.Authenticator.AAGUID, &transports, &host); err != nil {
			return nil, err
		}
		c.Authenticator.SignCount = uint32(count)
		c.Flags = webauthn.CredentialFlags{
			UserPresent:    flags&flagPresent != 0,
			UserVerified:   flags&flagVerified != 0,
			BackupEligible: flags&flagBackupEligible != 0,
			BackupState:    flags&flagBackupState != 0,
		}
		for _, t := range strings.Split(transports, ",") {
			if t != "" {
				c.Transport = append(c.Transport, protocol.AuthenticatorTransport(t))
			}
		}
		u.creds = append(u.creds, c)
		u.hosts = append(u.hosts, host)
		u.rowIDs[string(c.ID)] = rowID
	}
	return u, rows.Err()
}

const (
	flagPresent = 1 << iota
	flagVerified
	flagBackupEligible
	flagBackupState
)

func packFlags(f webauthn.CredentialFlags) int64 {
	var n int64
	if f.UserPresent {
		n |= flagPresent
	}
	if f.UserVerified {
		n |= flagVerified
	}
	if f.BackupEligible {
		n |= flagBackupEligible
	}
	if f.BackupState {
		n |= flagBackupState
	}
	return n
}

func descriptors(creds []webauthn.Credential) []protocol.CredentialDescriptor {
	out := make([]protocol.CredentialDescriptor, len(creds))
	for i, c := range creds {
		out[i] = c.Descriptor()
	}
	return out
}

// storeCeremony saves session data under a fresh random key and returns the key.
func (s *Service) storeCeremony(ctx context.Context, kind string, userID, sessionID int64, action string, sd *webauthn.SessionData) (string, error) {
	data, err := json.Marshal(sd)
	if err != nil {
		return "", err
	}
	key, hash := auth.NewToken()
	now := s.now()
	var uid any
	if userID != 0 {
		uid = userID
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_ceremonies WHERE expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO passkey_ceremonies (key_hash, kind, user_id, session_id, action, data, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			hash, kind, uid, sessionID, action, string(data), now.Add(ceremonyTTL).Unix())
		return err
	})
	return key, err
}

type ceremony struct {
	userID    int64
	sessionID int64
	action    string
	data      webauthn.SessionData
}

const (
	proofLink  = "link:"
	proofGrant = "grant:"
	// proofRecovery has nothing to use up: the recovery session itself was the proof.
	proofRecovery = "recovery"
)

// takeCeremony removes and returns a ceremony: it can be finished only once,
// and a failed finish burns it.
func (s *Service) takeCeremony(ctx context.Context, kind, key string) (ceremony, error) {
	var c ceremony
	hash := hashToken(key)
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		var (
			uid     sql.NullInt64
			data    string
			expires int64
		)
		err := tx.QueryRowContext(ctx, `SELECT user_id, session_id, action, data, expires_at FROM passkey_ceremonies WHERE key_hash = ? AND kind = ?`, hash, kind).
			Scan(&uid, &c.sessionID, &c.action, &data, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCeremony
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_ceremonies WHERE key_hash = ?`, hash); err != nil {
			return err
		}
		if expires <= s.now().Unix() {
			return ErrCeremony
		}
		c.userID = uid.Int64
		return json.Unmarshal([]byte(data), &c.data)
	})
	return c, err
}

// BeginRegistration starts adding a passkey for the user; the caller sends the
// options to the browser and keeps the returned ceremony id for the finish call.
func (s *Service) BeginRegistration(ctx context.Context, userID int64, a Authorization) (*protocol.CredentialCreation, string, error) {
	wa, err := s.webauthn(ctx)
	if err != nil {
		return nil, "", err
	}
	u, err := s.loadUser(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	proof, err := s.authorizeRegistration(ctx, u, wa.Config.RPID, a)
	if err != nil {
		return nil, "", err
	}
	opts, sd, err := wa.BeginRegistration(u,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(descriptors(u.creds)),
	)
	if err != nil {
		return nil, "", err
	}
	key, err := s.storeCeremony(ctx, kindRegister, userID, a.SessionID, proof, sd)
	return opts, key, err
}

// authorizeRegistration checks, without using it, what lets the user add a
// passkey. The returned proof names the link or grant to use up when the
// registration succeeds; it is empty for a fresh sign-in.
func (s *Service) authorizeRegistration(ctx context.Context, u *waUser, host string, a Authorization) (string, error) {
	if a.LinkToken != "" {
		l, err := s.Auth.PeekLink(ctx, auth.LinkPasskey, a.LinkToken)
		if err != nil || l.UserID != u.id {
			return "", ErrNotAuthorized
		}
		return proofLink + hex.EncodeToString(hashToken(a.LinkToken)), nil
	}
	if a.Recovery {
		return proofRecovery, nil
	}
	// A passkey for another address cannot prove anything here, so it asks no more than having none.
	if !u.worksAt(host) {
		if !a.Fresh {
			return "", ErrNotAuthorized
		}
		return "", nil
	}
	if a.Grant == "" || a.Nonce == "" {
		return "", ErrNotAuthorized
	}
	var n int
	err := s.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM stepup_grants
		WHERE token_hash = ? AND nonce_hash = ? AND user_id = ? AND action = ? AND used_at IS NULL AND expires_at > ?`,
		hashToken(a.Grant), hashToken(a.Nonce), u.id, ActionAddPasskey, s.now().Unix()).Scan(&n)
	if err != nil || n != 1 {
		return "", ErrNotAuthorized
	}
	return proofGrant + hex.EncodeToString(hashToken(a.Grant)) + ":" + hex.EncodeToString(hashToken(a.Nonce)), nil
}

// useProof uses up the link or grant a registration was authorized by, in the
// transaction that stores the passkey; it fails if it was used meanwhile. A
// grant's expiry is checked at begin only: it is shorter than a ceremony.
func (s *Service) useProof(ctx context.Context, tx *sql.Tx, proof string, userID int64, host string) error {
	now := s.now().Unix()
	var res sql.Result
	var err error
	switch {
	case proof == "":
		// Without a proof only a user's first passkey for this address is allowed, so ceremonies begun together cannot all finish.
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_id = ? AND host IN ('', ?)`, userID, strings.ToLower(host)).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return ErrNotAuthorized
		}
		return nil
	case proof == proofRecovery:
		return nil
	case strings.HasPrefix(proof, proofLink):
		h, derr := hex.DecodeString(strings.TrimPrefix(proof, proofLink))
		if derr != nil {
			return ErrNotAuthorized
		}
		res, err = tx.ExecContext(ctx, `UPDATE links SET used_at = ?
			WHERE token_hash = ? AND kind = ? AND user_id = ? AND used_at IS NULL AND expires_at > ?`,
			now, h, auth.LinkPasskey, userID, now)
	case strings.HasPrefix(proof, proofGrant):
		parts := strings.SplitN(strings.TrimPrefix(proof, proofGrant), ":", 2)
		if len(parts) != 2 {
			return ErrNotAuthorized
		}
		th, e1 := hex.DecodeString(parts[0])
		nh, e2 := hex.DecodeString(parts[1])
		if e1 != nil || e2 != nil {
			return ErrNotAuthorized
		}
		res, err = tx.ExecContext(ctx, `UPDATE stepup_grants SET used_at = ?
			WHERE token_hash = ? AND nonce_hash = ? AND user_id = ? AND action = ? AND used_at IS NULL`,
			now, th, nh, userID, ActionAddPasskey)
	default:
		return ErrNotAuthorized
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotAuthorized
	}
	return nil
}

// maker is whose link a passkey is being added through, 0 for nobody's.
func (s *Service) maker(ctx context.Context, tx *sql.Tx, c ceremony) (int64, error) {
	if h, ok := strings.CutPrefix(c.action, proofLink); ok {
		hash, err := hex.DecodeString(h)
		if err != nil {
			return 0, ErrNotAuthorized
		}
		return s.Auth.LinkMaker(ctx, tx, hash, c.userID)
	}
	by, err := s.Auth.SessionMaker(ctx, tx, c.sessionID, c.userID)
	if errors.Is(err, auth.ErrNoSession) {
		err = ErrNotAuthorized
	}
	return by, err
}

// FinishRegistration verifies the browser's attestation (the raw JSON body)
// and stores the new passkey under name.
func (s *Service) FinishRegistration(ctx context.Context, userID int64, ceremonyID, name string, response []byte) (Passkey, error) {
	c, err := s.takeCeremony(ctx, kindRegister, ceremonyID)
	if err != nil {
		return Passkey{}, err
	}
	if c.userID != userID {
		return Passkey{}, ErrCeremony
	}
	wa, err := s.webauthn(ctx)
	if err != nil {
		return Passkey{}, err
	}
	u, err := s.loadUser(ctx, userID)
	if err != nil {
		return Passkey{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return Passkey{}, fmt.Errorf("%w: %v", ErrVerify, err)
	}
	cred, err := wa.CreateCredential(u, c.data, parsed)
	if err != nil {
		return Passkey{}, fmt.Errorf("%w: %v", ErrVerify, err)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Passkey"
	}
	p := Passkey{Name: truncate(name, maxNameLen), CreatedAt: s.now().Unix()}
	transports := make([]string, len(cred.Transport))
	for i, t := range cred.Transport {
		transports[i] = string(t)
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.useProof(ctx, tx, c.action, userID, wa.Config.RPID); err != nil {
			return err
		}
		by, err := s.maker(ctx, tx, c)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO passkeys (user_id, credential_id, public_key, sign_count, name, created_at, flags, aaguid, transports, host, made_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, userID, cred.ID, cred.PublicKey, cred.Authenticator.SignCount, p.Name, p.CreatedAt,
			packFlags(cred.Flags), cred.Authenticator.AAGUID, strings.Join(transports, ","), strings.ToLower(wa.Config.RPID), by)
		if err != nil {
			return err
		}
		p.ID, err = res.LastInsertId()
		return err
	})
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return Passkey{}, ErrExists
	}
	return p, err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// BeginLogin starts a sign-in with a discoverable credential.
func (s *Service) BeginLogin(ctx context.Context) (*protocol.CredentialAssertion, string, error) {
	wa, err := s.webauthn(ctx)
	if err != nil {
		return nil, "", err
	}
	opts, sd, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	key, err := s.storeCeremony(ctx, kindLogin, 0, 0, "", sd)
	return opts, key, err
}

// FinishLogin verifies the assertion and returns the user and passkey ids; the
// caller creates the session. A disabled user is refused.
func (s *Service) FinishLogin(ctx context.Context, ceremonyID string, response []byte) (userID, passkeyID int64, err error) {
	c, err := s.takeCeremony(ctx, kindLogin, ceremonyID)
	if err != nil {
		return 0, 0, err
	}
	wa, err := s.webauthn(ctx)
	if err != nil {
		return 0, 0, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %v", ErrVerify, err)
	}
	var found *waUser
	handler := func(_, handle []byte) (webauthn.User, error) {
		if len(handle) != 8 {
			return nil, ErrVerify
		}
		u, err := s.loadUser(ctx, int64(binary.BigEndian.Uint64(handle)))
		found = u
		return u, err
	}
	_, cred, err := wa.ValidatePasskeyLogin(handler, c.data, parsed)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %v", ErrVerify, err)
	}
	if found.disabled {
		return 0, 0, auth.ErrDisabled
	}
	return found.id, found.rowIDs[string(cred.ID)], s.recordUse(ctx, found, cred, wa.Config.RPID)
}

// recordUse refuses a cloned authenticator (a sign counter that did not
// advance) and stores the new counter, flags and the host it just worked at.
func (s *Service) recordUse(ctx context.Context, u *waUser, cred *webauthn.Credential, host string) error {
	if cred.Authenticator.CloneWarning {
		return fmt.Errorf("%w: sign counter did not advance", ErrVerify)
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE passkeys SET sign_count = ?, flags = ?, last_used = ?, host = ? WHERE id = ? AND user_id = ?`,
			cred.Authenticator.SignCount, packFlags(cred.Flags), s.now().Unix(), strings.ToLower(host), u.rowIDs[string(cred.ID)], u.id)
		return err
	})
}

// ValidAction reports whether action names something a step-up can unlock.
func ValidAction(action string) bool {
	switch action {
	case ActionEmptyTrash, ActionAddPasskey, ActionRemovePasskey, ActionResetCode, ActionChangePassword:
		return true
	}
	id, ok := strings.CutPrefix(action, ActionDeletePrefix)
	if !ok || id == "" {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// BeginStepUp starts a passkey check for one action. The caller sets the
// returned nonce as a cookie and sends the options to the browser.
func (s *Service) BeginStepUp(ctx context.Context, userID int64, action string) (*protocol.CredentialAssertion, string, error) {
	if !ValidAction(action) {
		return nil, "", ErrAction
	}
	wa, err := s.webauthn(ctx)
	if err != nil {
		return nil, "", err
	}
	u, err := s.loadUser(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	if len(u.creds) == 0 {
		return nil, "", ErrNoPasskey
	}
	opts, sd, err := wa.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	nonce, err := s.storeCeremony(ctx, kindStepUp, userID, 0, action, sd)
	return opts, nonce, err
}

// FinishStepUp verifies the assertion and returns a single-use grant token for
// the action named at begin, valid for limits.StepUpTTL.
func (s *Service) FinishStepUp(ctx context.Context, userID int64, nonce string, response []byte) (string, error) {
	c, err := s.takeCeremony(ctx, kindStepUp, nonce)
	if err != nil {
		return "", err
	}
	if c.userID != userID {
		return "", ErrCeremony
	}
	wa, err := s.webauthn(ctx)
	if err != nil {
		return "", err
	}
	u, err := s.loadUser(ctx, userID)
	if err != nil {
		return "", err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrVerify, err)
	}
	cred, err := wa.ValidateLogin(u, c.data, parsed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrVerify, err)
	}
	if err := s.recordUse(ctx, u, cred, wa.Config.RPID); err != nil {
		return "", err
	}
	token, hash := auth.NewToken()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at) VALUES (?, ?, ?, ?, ?)`,
			hash, userID, hashToken(nonce), c.action, s.now().Add(limits.StepUpTTL).Unix())
		return err
	})
	return token, err
}

// ConsumeStepUp uses a grant. It succeeds once, and only for the user, nonce
// and action the grant was issued for.
func (s *Service) ConsumeStepUp(ctx context.Context, token, nonce string, userID int64, action string) error {
	if token == "" || nonce == "" {
		return ErrGrant
	}
	now := s.now().Unix()
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE stepup_grants SET used_at = ?
			WHERE token_hash = ? AND nonce_hash = ? AND user_id = ? AND action = ? AND used_at IS NULL AND expires_at > ?`,
			now, hashToken(token), hashToken(nonce), userID, action, now)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrGrant
		}
		return nil
	})
}

// List returns the user's passkeys, oldest first.
func (s *Service) List(ctx context.Context, userID int64) ([]Passkey, error) {
	here := ""
	switch wa, err := s.webauthn(ctx); {
	case err == nil:
		here = strings.ToLower(wa.Config.RPID)
	case !errors.Is(err, ErrNoPublicURL) && !errors.Is(err, errHost):
		return nil, err
	}
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, name, created_at, COALESCE(last_used, 0), host FROM passkeys WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Passkey{}
	for rows.Next() {
		var p Passkey
		var host string
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.LastUsed, &host); err != nil {
			return nil, err
		}
		p.OtherAddress = here != "" && host != "" && host != here
		out = append(out, p)
	}
	return out, rows.Err()
}

// Rename changes a passkey's name.
func (s *Service) Rename(ctx context.Context, userID, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("name is empty")
	}
	return s.changeOne(ctx, `UPDATE passkeys SET name = ? WHERE id = ? AND user_id = ?`, []any{truncate(name, maxNameLen), id, userID})
}

// Delete removes a passkey. allow, when given, is asked once nothing else can
// write, so what it saw still holds when the passkey goes.
func (s *Service) Delete(ctx context.Context, userID, id int64, allow ...func() error) error {
	return s.changeOne(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ?`, []any{id, userID}, allow...)
}

func (s *Service) changeOne(ctx context.Context, q string, args []any, allow ...func() error) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, ok := range allow {
			if err := ok(); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func hashToken(plain string) []byte {
	h := sha256.Sum256([]byte(plain))
	return h[:]
}
