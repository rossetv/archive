// Package auth holds users, groups, sessions, one-time links, passwords and
// TOTP. Every secret token is random and stored only as a SHA-256 hash.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"github.com/rossetv/archive/internal/db"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidLink        = errors.New("invalid or expired link")
	ErrNoSession          = errors.New("no session")
	ErrDisabled           = errors.New("user is disabled")
	ErrNotFound           = errors.New("not found")
	ErrLastAdmin          = errors.New("this would leave no enabled user who can manage settings")
	ErrFullAccess         = errors.New("At least one person must keep every permission and every collection. Give somebody full access in a way this change leaves alone, then try again.") //nolint:staticcheck,revive // shown to people as written
	ErrSetupDone          = errors.New("setup is already done")
	ErrTOTPCode           = errors.New("invalid code")
	// ErrTOTPLost means the stored authenticator secret cannot be read, as
	// after the key file was lost: the code must be set up again.
	ErrTOTPLost = errors.New("authenticator secret cannot be read")
)

// SecretSealer encrypts small secrets at rest; name binds a ciphertext to its use.
type SecretSealer interface {
	Seal(name string, plain []byte) ([]byte, error)
	Open(name string, ct []byte) ([]byte, error)
}

// Service is the entry point to everything in this package.
type Service struct {
	DB     *db.DB
	Sealer SecretSealer
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// NewToken returns a random token and the hash to store for it.
func NewToken() (plain string, hash []byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("auth: no randomness: " + err.Error())
	}
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, hashToken(plain)
}

func hashToken(plain string) []byte {
	h := sha256.Sum256([]byte(plain))
	return h[:]
}

// rowQuerier is satisfied by *sql.DB and *sql.Tx.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func mapNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
