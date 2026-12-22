package passkey

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
)

const origin = "https://archive.example.com"

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type sealer struct{}

func (sealer) Seal(_ string, p []byte) ([]byte, error) { return p, nil }
func (sealer) Open(_ string, c []byte) ([]byte, error) { return c, nil }

func setup(t *testing.T) (*Service, *clock) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	c := &clock{t: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)}
	a := &auth.Service{DB: d, Sealer: sealer{}, Now: c.now}
	return &Service{DB: d, Auth: a, Now: c.now, PublicURL: func(context.Context) (string, error) { return origin, nil }}, c
}

func newUser(t *testing.T, s *Service, email string) int64 {
	t.Helper()
	id, err := s.Auth.CreateUser(context.Background(), email, "Alex")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// authenticator is a software passkey: an ES256 key that signs what a browser would send.
type authenticator struct {
	key     *ecdsa.PrivateKey
	credID  []byte
	handle  []byte
	counter uint32
}

func newAuthenticator(t *testing.T) *authenticator {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{key: k, credID: id}
}

var b64 = base64.RawURLEncoding

func clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin})
	return b
}

func (a *authenticator) rpHash() []byte {
	h := sha256.Sum256([]byte("archive.example.com"))
	return h[:]
}

func (a *authenticator) register(t *testing.T, challenge string) []byte {
	t.Helper()
	pub, err := a.key.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		t.Fatal(err)
	}
	x, y := pub[1:33], pub[33:]
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		t.Fatal(err)
	}
	ad := append([]byte{}, a.rpHash()...)
	ad = append(ad, 0x01|0x04|0x40) // present, verified, attested data
	ad = binary.BigEndian.AppendUint32(ad, a.counter)
	ad = append(ad, make([]byte, 16)...)
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(a.credID)))
	ad = append(ad, a.credID...)
	ad = append(ad, cose...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	if err != nil {
		t.Fatal(err)
	}
	return mustJSON(map[string]any{
		"id": b64.EncodeToString(a.credID), "rawId": b64.EncodeToString(a.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(clientData("webauthn.create", challenge)),
			"attestationObject": b64.EncodeToString(att),
		},
	})
}

func (a *authenticator) assert(challenge string, userHandle []byte) []byte {
	return a.assertAt(challenge, userHandle, a.counter+1)
}

func (a *authenticator) assertAt(challenge string, userHandle []byte, counter uint32) []byte {
	a.counter = counter
	ad := append([]byte{}, a.rpHash()...)
	ad = append(ad, 0x01|0x04)
	ad = binary.BigEndian.AppendUint32(ad, counter)
	cd := clientData("webauthn.get", challenge)
	ch := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), ch[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	resp := map[string]any{
		"clientDataJSON":    b64.EncodeToString(cd),
		"authenticatorData": b64.EncodeToString(ad),
		"signature":         b64.EncodeToString(sig),
	}
	if userHandle != nil {
		resp["userHandle"] = b64.EncodeToString(userHandle)
	}
	return mustJSON(map[string]any{
		"id": b64.EncodeToString(a.credID), "rawId": b64.EncodeToString(a.credID), "type": "public-key", "response": resp,
	})
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// enroll registers a fresh authenticator for the user using a fresh sign-in.
func enroll(t *testing.T, s *Service, uid int64, authz Authorization) *authenticator {
	t.Helper()
	ctx := context.Background()
	au := newAuthenticator(t)
	au.handle = userHandle(uid)
	opts, id, err := s.BeginRegistration(ctx, uid, authz)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRegistration(ctx, uid, id, "Laptop", au.register(t, opts.Response.Challenge.String())); err != nil {
		t.Fatal(err)
	}
	return au
}

func stepUp(t *testing.T, s *Service, uid int64, au *authenticator, action string) (token, nonce string) {
	t.Helper()
	ctx := context.Background()
	opts, nonce, err := s.BeginStepUp(ctx, uid, action)
	if err != nil {
		t.Fatal(err)
	}
	token, err = s.FinishStepUp(ctx, uid, nonce, au.assert(opts.Response.Challenge.String(), nil))
	if err != nil {
		t.Fatal(err)
	}
	return token, nonce
}

func TestFirstPasskeyNeedsFreshSignInOrLink(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	if _, _, err := s.BeginRegistration(ctx, uid, Authorization{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("stale sign-in: %v", err)
	}
	enroll(t, s, uid, Authorization{Fresh: true})

	other := newUser(t, s, "sam@example.com")
	link, err := s.Auth.IssueLink(ctx, auth.LinkPasskey, &other, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.BeginRegistration(ctx, uid, Authorization{LinkToken: link}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("link for another user: %v", err)
	}
	enroll(t, s, other, Authorization{LinkToken: link})
	if _, _, err := s.BeginRegistration(ctx, other, Authorization{LinkToken: link}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("a link works once: %v", err)
	}
}

func TestSecondPasskeyNeedsAnAssertionWithAnExistingOne(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	first := enroll(t, s, uid, Authorization{Fresh: true})

	if _, _, err := s.BeginRegistration(ctx, uid, Authorization{Fresh: true}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("fresh sign-in is not enough for a second passkey: %v", err)
	}
	tok, nonce := stepUp(t, s, uid, first, ActionAddPasskey)
	enroll(t, s, uid, Authorization{Grant: tok, Nonce: nonce})
	list, err := s.List(ctx, uid)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %v, %v", list, err)
	}
}

func TestLoginReturnsTheUserAndRefusesReplayedCounter(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	au := enroll(t, s, uid, Authorization{Fresh: true})
	newUser(t, s, "sam@example.com")

	opts, id, err := s.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.FinishLogin(ctx, id, au.assert(opts.Response.Challenge.String(), au.handle))
	if err != nil || got != uid {
		t.Fatalf("login = %d, %v", got, err)
	}
	if _, err := s.FinishLogin(ctx, id, au.assert("x", au.handle)); !errors.Is(err, ErrCeremony) {
		t.Fatalf("ceremony reused: %v", err)
	}

	opts, id, _ = s.BeginLogin(ctx)
	if _, err := s.FinishLogin(ctx, id, au.assertAt(opts.Response.Challenge.String(), au.handle, 1)); !errors.Is(err, ErrVerify) {
		t.Fatalf("counter went back: %v", err)
	}
}

func TestAPasskeyKeepsTheHostItWasMadeForAndAUseSetsItRight(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	au := enroll(t, s, uid, Authorization{Fresh: true})
	want, _ := url.Parse(origin)
	host := func() (h string) {
		if err := s.DB.R.QueryRowContext(ctx, `SELECT host FROM passkeys`).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	if got := host(); got != want.Hostname() {
		t.Fatalf("new passkey: host %q", got)
	}
	// The whole origin is kept too: it shows that the address, port and all, is right.
	checkedAt := func() (o string) {
		if err := s.DB.R.QueryRowContext(ctx, `SELECT origin FROM passkeys`).Scan(&o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	if got := checkedAt(); got != origin {
		t.Errorf("new passkey: origin %q", got)
	}
	// As a passkey older than the columns.
	if _, err := s.DB.W.Exec(`UPDATE passkeys SET host = '', origin = ''`); err != nil {
		t.Fatal(err)
	}
	opts, id, err := s.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishLogin(ctx, id, au.assert(opts.Response.Challenge.String(), au.handle)); err != nil {
		t.Fatal(err)
	}
	if got := host(); got != want.Hostname() {
		t.Errorf("after signing in: host %q", got)
	}
	if got := checkedAt(); got != origin {
		t.Errorf("after signing in: origin %q", got)
	}
}

func TestLoginRefusesWrongSignatureAndDisabledUser(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	au := enroll(t, s, uid, Authorization{Fresh: true})

	opts, id, _ := s.BeginLogin(ctx)
	forger := *au
	forger.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := s.FinishLogin(ctx, id, forger.assert(opts.Response.Challenge.String(), au.handle)); !errors.Is(err, ErrVerify) {
		t.Fatalf("forged: %v", err)
	}

	if _, err := s.DB.W.ExecContext(ctx, `UPDATE users SET disabled = 1 WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	opts, id, _ = s.BeginLogin(ctx)
	if _, err := s.FinishLogin(ctx, id, au.assert(opts.Response.Challenge.String(), au.handle)); !errors.Is(err, auth.ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
}

func TestStepUpGrantIsSingleUseAndBound(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	au := enroll(t, s, uid, Authorization{Fresh: true})
	other := newUser(t, s, "sam@example.com")

	tok, nonce := stepUp(t, s, uid, au, "delete_forever:42")
	for name, c := range map[string]struct {
		nonce  string
		user   int64
		action string
	}{
		"wrong nonce":  {"other", uid, "delete_forever:42"},
		"wrong user":   {nonce, other, "delete_forever:42"},
		"wrong action": {nonce, uid, "delete_forever:43"},
		"other action": {nonce, uid, ActionEmptyTrash},
	} {
		if err := s.ConsumeStepUp(ctx, tok, c.nonce, c.user, c.action); !errors.Is(err, ErrGrant) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.ConsumeStepUp(ctx, tok, nonce, uid, "delete_forever:42"); err != nil {
		t.Fatalf("right grant refused after wrong tries: %v", err)
	}
	if err := s.ConsumeStepUp(ctx, tok, nonce, uid, "delete_forever:42"); !errors.Is(err, ErrGrant) {
		t.Fatalf("second use: %v", err)
	}
}

func TestStepUpExpiresAndRejectsUnknownActions(t *testing.T) {
	s, clk := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	au := enroll(t, s, uid, Authorization{Fresh: true})

	if _, _, err := s.BeginStepUp(ctx, uid, "delete_forever:abc"); !errors.Is(err, ErrAction) {
		t.Fatalf("bad action: %v", err)
	}
	tok, nonce := stepUp(t, s, uid, au, ActionEmptyTrash)
	clk.add(limits.StepUpTTL + time.Second)
	if err := s.ConsumeStepUp(ctx, tok, nonce, uid, ActionEmptyTrash); !errors.Is(err, ErrGrant) {
		t.Fatalf("expired grant: %v", err)
	}

	opts, nonce, _ := s.BeginStepUp(ctx, uid, ActionEmptyTrash)
	clk.add(ceremonyTTL + time.Second)
	if _, err := s.FinishStepUp(ctx, uid, nonce, au.assert(opts.Response.Challenge.String(), nil)); !errors.Is(err, ErrCeremony) {
		t.Fatalf("expired ceremony: %v", err)
	}
}

func TestStepUpFinishRefusesAnotherUsersCeremony(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	au := enroll(t, s, uid, Authorization{Fresh: true})
	other := newUser(t, s, "sam@example.com")

	opts, nonce, _ := s.BeginStepUp(ctx, uid, ActionEmptyTrash)
	if _, err := s.FinishStepUp(ctx, other, nonce, au.assert(opts.Response.Challenge.String(), nil)); !errors.Is(err, ErrCeremony) {
		t.Fatalf("other user: %v", err)
	}
	if _, _, err := s.BeginStepUp(ctx, other, ActionEmptyTrash); !errors.Is(err, ErrNoPasskey) {
		t.Fatalf("no passkey: %v", err)
	}
}

func TestRenameAndDeleteAreScopedToTheOwner(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	enroll(t, s, uid, Authorization{Fresh: true})
	other := newUser(t, s, "sam@example.com")
	list, _ := s.List(ctx, uid)
	id := list[0].ID

	if err := s.Rename(ctx, other, id, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename by other: %v", err)
	}
	if err := s.Delete(ctx, other, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete by other: %v", err)
	}
	if err := s.Rename(ctx, uid, id, "Phone"); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.List(ctx, uid); list[0].Name != "Phone" {
		t.Fatalf("name = %q", list[0].Name)
	}
	if err := s.Delete(ctx, uid, id); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.List(ctx, uid); len(list) != 0 {
		t.Fatalf("list = %v", list)
	}
}

func TestLinkWithoutUserIsRefused(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	link, err := s.Auth.IssueLink(ctx, auth.LinkPasskey, nil, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.BeginRegistration(ctx, uid, Authorization{LinkToken: link}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("link naming no user: %v", err)
	}
}

func TestFailedFinishLeavesTheLinkUsable(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	link, err := s.Auth.IssueLink(ctx, auth.LinkPasskey, &uid, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := s.BeginRegistration(ctx, uid, Authorization{LinkToken: link})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRegistration(ctx, uid, id, "Laptop", []byte(`{}`)); !errors.Is(err, ErrVerify) {
		t.Fatalf("bad attestation: %v", err)
	}
	enroll(t, s, uid, Authorization{LinkToken: link})
}

func TestTwoFinishesOnOneLinkStoreOnePasskey(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	link, err := s.Auth.IssueLink(ctx, auth.LinkPasskey, &uid, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Both ceremonies begin before either finishes, so neither begin can see a consumed link.
	var bodies [2][]byte
	var ids [2]string
	for i := range bodies {
		au := newAuthenticator(t)
		opts, id, err := s.BeginRegistration(ctx, uid, Authorization{LinkToken: link})
		if err != nil {
			t.Fatal(err)
		}
		bodies[i], ids[i] = au.register(t, opts.Response.Challenge.String()), id
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.FinishRegistration(ctx, uid, ids[i], "Key", bodies[i])
		}()
	}
	wg.Wait()
	list, err := s.List(ctx, uid)
	if err != nil || len(list) != 1 {
		t.Fatalf("passkeys = %v, %v (errors %v)", list, err, errs)
	}
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("exactly one finish succeeds: %v", errs)
	}
}

func TestGrantExpiringDuringTheCeremonyStillFinishes(t *testing.T) {
	s, c := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	first := enroll(t, s, uid, Authorization{Fresh: true})
	tok, nonce := stepUp(t, s, uid, first, ActionAddPasskey)
	au := newAuthenticator(t)
	opts, id, err := s.BeginRegistration(ctx, uid, Authorization{Grant: tok, Nonce: nonce})
	if err != nil {
		t.Fatal(err)
	}
	c.add(limits.StepUpTTL + time.Second)
	if _, err := s.FinishRegistration(ctx, uid, id, "Phone", au.register(t, opts.Response.Challenge.String())); err != nil {
		t.Fatalf("finish after the grant lapsed: %v", err)
	}
}

func TestOnlyOneProoflessCeremonyStoresAPasskey(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	var ids [2]string
	var bodies [2][]byte
	for i := range ids {
		opts, id, err := s.BeginRegistration(ctx, uid, Authorization{Fresh: true})
		if err != nil {
			t.Fatal(err)
		}
		ids[i], bodies[i] = id, newAuthenticator(t).register(t, opts.Response.Challenge.String())
	}
	if _, err := s.FinishRegistration(ctx, uid, ids[0], "One", bodies[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRegistration(ctx, uid, ids[1], "Two", bodies[1]); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("second proofless finish: %v", err)
	}
	if list, _ := s.List(ctx, uid); len(list) != 1 {
		t.Fatalf("passkeys = %v", list)
	}
}

func TestAPasskeyForAnotherAddressIsMarkedAndDoesNotBlockANewOne(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	enroll(t, s, uid, Authorization{Fresh: true})
	// As after the public address changed.
	if _, err := s.DB.W.Exec(`UPDATE passkeys SET host = 'old.example.com'`); err != nil {
		t.Fatal(err)
	}

	list, err := s.List(ctx, uid)
	if err != nil || len(list) != 1 || !list[0].OtherAddress {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, _, err := s.BeginRegistration(ctx, uid, Authorization{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("stale sign-in: %v", err)
	}
	enroll(t, s, uid, Authorization{Fresh: true})
	if list, err = s.List(ctx, uid); err != nil || len(list) != 2 || list[1].OtherAddress {
		t.Fatalf("after adding: %+v, %v", list, err)
	}
}

func TestAnIPPublicAddressStillListsPasskeys(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	uid := newUser(t, s, "alex@example.com")
	enroll(t, s, uid, Authorization{Fresh: true})
	for _, address := range []string{"https://192.168.1.5", "http://127.0.0.1"} {
		s.PublicURL = func(context.Context) (string, error) { return address, nil }
		if list, err := s.List(ctx, uid); err != nil || len(list) != 1 || list[0].OtherAddress {
			t.Fatalf("%s: list = %+v, %v", address, list, err)
		}
		if _, _, err := s.BeginLogin(ctx); err == nil {
			t.Fatalf("%s: a passkey sign-in began", address)
		}
	}
}
