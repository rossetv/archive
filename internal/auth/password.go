package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"

	"github.com/rossetv/archive/internal/limits"
)

// Argon2id parameters follow the OWASP minimum (19 MiB, 2 iterations, 1 lane),
// which keeps memory low on a small machine.
const (
	argonTime    = 2
	argonMemKiB  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16
	minPassword  = 12
	maxPassword  = 1024
)

// argonSlots bounds concurrent argon2 runs, each of which holds ~19 MiB.
var argonSlots = make(chan struct{}, limits.ArgonConcurrency)

func argonKey(ctx context.Context, password, salt []byte, t, m uint32, p uint8, n uint32) ([]byte, error) {
	select {
	case argonSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-argonSlots }()
	return argon2.IDKey(password, salt, t, m, p, n), nil
}

// HashPassword returns a PHC-format argon2id string.
func HashPassword(ctx context.Context, password string) (string, error) {
	if len(password) < minPassword || len(password) > maxPassword {
		return "", errBad(fmt.Sprintf("password must be %d to %d characters", minPassword, maxPassword))
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := argonKey(ctx, []byte(password), salt, argonTime, argonMemKiB, argonThreads, argonKeyLen)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemKiB, argonTime, argonThreads,
		enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword checks password against a PHC string in constant time. The
// error is only the context ending while waiting for a hashing slot.
func VerifyPassword(ctx context.Context, password, phc string) (bool, error) {
	parts := strings.Split(phc, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, nil
	}
	var ver int
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &ver); err != nil || ver != argon2.Version {
		return false, nil
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false, nil
	}
	// Cap what a stored string can ask for, so a bad row cannot exhaust memory.
	if m > 256*1024 || t > 10 || p == 0 || p > 8 {
		return false, nil
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[4])
	want, err2 := enc.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false, nil
	}
	got, err := argonKey(ctx, []byte(password), salt, t, m, p, uint32(len(want)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// SetPassword stores a new password hash for the user.
func (s *Service) SetPassword(ctx context.Context, userID int64, password string) error {
	h, err := HashPassword(ctx, password)
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return setHashTx(ctx, tx, userID, h, nil) })
}

func setHashTx(ctx context.Context, tx *sql.Tx, userID int64, hash string, o Origin) error {
	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, password_origin = ?, failed_logins = 0, locked_until = NULL WHERE id = ?`, hash, o, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// dummyHash makes an unknown email cost as much as a known one.
var dummyHash, _ = HashPassword(context.Background(), "not-a-real-password")

// PasswordSignIn checks email, password and the 6-digit code and starts a
// session. Every refusal is ErrInvalidCredentials (other errors are internal
// faults).
func (s *Service) PasswordSignIn(ctx context.Context, email, password, code, ip, ua string) (session string, userID int64, err error) {
	now := s.now()
	ttl, err := s.SessionLifetime(ctx, KindNormal)
	if err != nil {
		return "", 0, err
	}
	var (
		id       int64
		hash     sql.NullString
		sealed   []byte
		lastStep int64
		allowed  bool
	)
	// The attempt is reserved before the slow hash, so parallel guesses cannot
	// all pass a lock check made earlier.
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var (
			locked   sql.NullInt64
			disabled bool
			failed   int
		)
		err := tx.QueryRowContext(ctx, `SELECT id, password_hash, totp_secret_enc, locked_until, disabled, totp_last_step, failed_logins
			FROM users WHERE email = ? COLLATE NOCASE`, strings.TrimSpace(email)).
			Scan(&id, &hash, &sealed, &locked, &disabled, &lastStep, &failed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if disabled || !hash.Valid || sealed == nil || (locked.Valid && locked.Int64 > now.Unix()) {
			return nil
		}
		allowed = true
		if failed+1 >= limits.LoginFailuresBeforeLock {
			_, err = tx.ExecContext(ctx, `UPDATE users SET failed_logins = 0, locked_until = ? WHERE id = ?`,
				now.Add(limits.LockDuration).Unix(), id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE users SET failed_logins = failed_logins + 1 WHERE id = ?`, id)
		}
		return err
	})
	if err != nil {
		return "", 0, err
	}
	if !allowed {
		if _, err := VerifyPassword(ctx, password, dummyHash); err != nil {
			return "", 0, err
		}
		return "", 0, ErrInvalidCredentials
	}
	step, codeOK := int64(0), false
	ok, err := VerifyPassword(ctx, password, hash.String)
	if err != nil {
		return "", 0, err
	}
	if ok {
		step, codeOK, err = s.checkCode(sealed, code, lastStep, now)
		if err != nil {
			return "", 0, err
		}
	}
	if !ok || !codeOK {
		return "", 0, ErrInvalidCredentials
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		// The step only moves forward, so two sign-ins with one code cannot both win.
		res, err := tx.ExecContext(ctx, `UPDATE users SET failed_logins = 0, locked_until = NULL, totp_last_step = ?
			WHERE id = ? AND totp_last_step < ? AND password_hash = ? AND totp_secret_enc = ?`, step, id, step, hash.String, sealed)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrInvalidCredentials
		}
		var pw, second Origin
		if err := tx.QueryRowContext(ctx, `SELECT password_origin, code_origin FROM users WHERE id = ?`, id).Scan(&pw, &second); err != nil {
			return err
		}
		session, err = s.insertSession(ctx, tx, Session{UserID: id, Kind: KindNormal, Origin: pw.with(second...), IP: ip, UserAgent: ua}, ttl, true)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return session, id, nil
}
