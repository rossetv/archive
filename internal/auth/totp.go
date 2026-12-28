package auth

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"
)

const (
	totpIssuer = "Archive"
	totpPeriod = 30
	totpSealAs = "totp"
)

var totpOpts = hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}

// BeginTOTP makes a new secret and its otpauth URL. Nothing is stored until
// ConfirmTOTP sees a valid code for it.
func (s *Service) BeginTOTP(ctx context.Context, userID int64) (secret, url string, err error) {
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return "", "", err
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: totpIssuer, AccountName: u.Email})
	if err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// ConfirmTOTP checks a code against the secret from BeginTOTP and stores the
// secret, sealed. keep and linkToken are as for spendOwnLink.
func (s *Service) ConfirmTOTP(ctx context.Context, userID int64, secret, code string, keep int64, linkToken string) error {
	now := s.now()
	step, ok := matchStep(secret, code, 0, now)
	if !ok {
		return ErrTOTPCode
	}
	sealed, err := s.Sealer.Seal(totpSealAs, []byte(secret))
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		// Before the link is spent below.
		origin, err := s.changeOrigin(ctx, tx, userID, keep, linkToken)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE users SET totp_secret_enc = ?, code_origin = ?, totp_last_step = ?, failed_logins = 0, locked_until = NULL WHERE id = ?`, sealed, origin, step, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return s.spendOwnLink(ctx, tx, userID, keep, linkToken)
	})
}

// checkCode opens the sealed secret and matches the code, refusing any step
// at or before lastStep.
func (s *Service) checkCode(sealed []byte, code string, lastStep int64, now time.Time) (int64, bool, error) {
	secret, err := s.Sealer.Open(totpSealAs, sealed)
	if err != nil {
		return 0, false, ErrTOTPLost
	}
	step, ok := matchStep(string(secret), code, lastStep, now)
	return step, ok, nil
}

// matchStep accepts the current step and one either side, and returns the
// step that matched.
func matchStep(secret, code string, lastStep int64, now time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return 0, false
	}
	cur := now.Unix() / totpPeriod
	for _, step := range []int64{cur, cur - 1, cur + 1} {
		if step <= lastStep {
			continue
		}
		ok, err := hotp.ValidateCustom(code, uint64(step), secret, totpOpts)
		if err == nil && ok {
			return step, true
		}
	}
	return 0, false
}

// TOTPReadable reports whether the user's stored authenticator secret can be
// read; it is false when there is none or the key that sealed it is gone.
func (s *Service) TOTPReadable(ctx context.Context, userID int64) (bool, error) {
	var sealed []byte
	err := s.DB.R.QueryRowContext(ctx, `SELECT totp_secret_enc FROM users WHERE id = ?`, userID).Scan(&sealed)
	if err != nil {
		return false, mapNoRows(err)
	}
	if sealed == nil {
		return false, nil
	}
	_, err = s.Sealer.Open(totpSealAs, sealed)
	return err == nil, nil
}
