package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rossetv/archive/internal/db"
)

// Secret names and the hosts they may be sent to. A password's host is the
// configured server, the SES secret key's is "region/bucket".
const (
	AnthropicKey = "anthropic_key"
	OpenAIKey    = "openai_key"
	MailPassword = "mail_password"
	SESSecretKey = "ses_secret_key"
	SMTPPassword = "smtp_password"
	// PDFPassword seals a person's password for locked PDFs; its host is their user id in decimal.
	PDFPassword = "pdf_password"

	AnthropicHost = "api.anthropic.com"
	OpenAIHost    = "api.openai.com"
)

const keyCheckSetting = "secrets_key_check"

var (
	// ErrHostMismatch means the secret is stored for a different host.
	ErrHostMismatch = errors.New("secrets: secret is stored for a different host")
	// ErrNeedsReentry means the secret is unset or cannot be decrypted with the current key.
	ErrNeedsReentry = errors.New("secrets: secret must be entered again")
)

// Status describes a secret without revealing it.
type Status struct {
	Set          bool
	SetAt        time.Time
	NeedsReentry bool
	Host         string
	// Untried says no call has worked with it since it was saved.
	Untried bool
}

// Store keeps encrypted secrets in the database.
type Store struct {
	db  *db.DB
	gcm cipher.AEAD
	// KeyChanged is true when the database was written with a different key, so
	// secrets saved before now need entering again.
	KeyChanged bool
}

// New returns a Store using key. It checks the key against a value saved in
// the database; if the key differs (a lost key file), it records the new key
// and sets KeyChanged. Old secrets then report NeedsReentry.
func New(ctx context.Context, d *db.DB, key Key) (*Store, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("secrets: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: gcm: %w", err)
	}
	s := &Store{db: d, gcm: gcm}

	var stored string
	err = d.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, keyCheckSetting).Scan(&stored)
	switch {
	case err == nil:
		var enc string
		_ = json.Unmarshal([]byte(stored), &enc)
		raw, _ := base64.StdEncoding.DecodeString(enc)
		if _, ok := s.openRaw(keyCheckSetting, "", raw); ok {
			return s, nil
		}
		s.KeyChanged = true
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("secrets: read key check: %w", err)
	}

	val, _ := json.Marshal(base64.StdEncoding.EncodeToString(s.seal(keyCheckSetting, "", []byte("archive"))))
	err = d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			keyCheckSetting, string(val))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("secrets: save key check: %w", err)
	}
	return s, nil
}

// aad binds a ciphertext to its name and host, so moving it to another name or host breaks decryption.
func aad(name, host string) []byte { return []byte(name + "\x00" + host) }

func (s *Store) seal(name, host string, plain []byte) []byte {
	nonce := make([]byte, s.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic("secrets: random source failed: " + err.Error())
	}
	return s.gcm.Seal(nonce, nonce, plain, aad(name, host))
}

func (s *Store) openRaw(name, host string, sealed []byte) ([]byte, bool) {
	n := s.gcm.NonceSize()
	if len(sealed) < n {
		return nil, false
	}
	plain, err := s.gcm.Open(nil, sealed[:n], sealed[n:], aad(name, host))
	return plain, err == nil
}

// Seal encrypts plaintext for a caller that keeps it itself. Only the same name and host open it.
func (s *Store) Seal(name, host, plaintext string) []byte {
	return s.seal(name, host, []byte(plaintext))
}

// Open returns what Seal was given, and false for another name, host or key.
func (s *Store) Open(name, host string, sealed []byte) (string, bool) {
	plain, ok := s.openRaw(name, host, sealed)
	return string(plain), ok
}

// Set stores plaintext for name, replacing any earlier value, to be sent only to host.
func (s *Store) Set(ctx context.Context, name, host, plaintext string) error {
	ct := s.seal(name, host, []byte(plaintext))
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO secrets(name, ciphertext, host, set_at, untried) VALUES(?, ?, ?, ?, 1)
			 ON CONFLICT(name) DO UPDATE SET ciphertext = excluded.ciphertext, host = excluded.host, set_at = excluded.set_at, untried = 1`,
			name, ct, host, time.Now().Unix())
		return err
	})
}

// MarkUsed records that a call with the secret has worked since it was saved.
func MarkUsed(ctx context.Context, d *db.DB, name string) error {
	var untried bool
	err := d.R.QueryRowContext(ctx, `SELECT untried FROM secrets WHERE name = ?`, name).Scan(&untried)
	// Asked first: nearly every call finds it already so.
	if errors.Is(err, sql.ErrNoRows) || err == nil && !untried {
		return nil
	}
	if err != nil {
		return err
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE secrets SET untried = 0 WHERE name = ?`, name)
		return err
	})
}

// Remove deletes the secret; removing an unset secret is not an error.
func (s *Store) Remove(ctx context.Context, name string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE name = ?`, name)
		return err
	})
}

func (s *Store) load(ctx context.Context, name string) (ct []byte, host string, setAt int64, untried, found bool, err error) {
	err = s.db.R.QueryRowContext(ctx, `SELECT ciphertext, host, set_at, untried FROM secrets WHERE name = ?`, name).
		Scan(&ct, &host, &setAt, &untried)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", 0, false, false, nil
	}
	return ct, host, setAt, untried, err == nil, err
}

// Status reports whether name is set. It never returns the value.
func (s *Store) Status(ctx context.Context, name string) (Status, error) {
	ct, host, setAt, untried, found, err := s.load(ctx, name)
	if err != nil || !found {
		return Status{}, err
	}
	_, ok := s.openRaw(name, host, ct)
	return Status{Set: true, SetAt: time.Unix(setAt, 0).UTC(), Untried: untried, NeedsReentry: !ok, Host: host}, nil
}

// Use returns the plaintext of name for internal use, only if host is the host
// it was stored for. Callers pass the host they are about to send it to.
func (s *Store) Use(ctx context.Context, name, host string) (string, error) {
	ct, stored, _, _, found, err := s.load(ctx, name)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrNeedsReentry
	}
	if stored != host {
		return "", ErrHostMismatch
	}
	plain, ok := s.openRaw(name, host, ct)
	if !ok {
		return "", ErrNeedsReentry
	}
	return string(plain), nil
}

// HostChanged clears the secret when newHost differs from the host it was stored for.
func (s *Store) HostChanged(ctx context.Context, name, newHost string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE name = ? AND host <> ?`, name, newHost)
		return err
	})
}
