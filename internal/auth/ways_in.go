package auth

import (
	"context"
)

// WaysIn is what a person holds to sign in with, whichever methods are on.
type WaysIn struct {
	Password bool // with an authenticator code that can be read
	Passkey  bool // known to work at the host
	Untried  bool // a passkey whose host was never kept
}

// Look reads things as they stand, outside any change of this package's.
func (s *Service) Look(ctx context.Context) View {
	return View{ctx: ctx, tx: s.DB.R, s: s}
}

// WaysIn returns what an enabled user can sign in with at host, "" being nowhere a
// passkey works. without is a passkey to leave out, 0 for none.
func (v View) WaysIn(userID int64, host string, without int64) (WaysIn, error) {
	var w WaysIn
	var hasPassword bool
	var sealed []byte
	err := v.tx.QueryRowContext(v.ctx, `SELECT password_hash IS NOT NULL, totp_secret_enc,
		? != '' AND EXISTS (SELECT 1 FROM passkeys WHERE user_id = users.id AND id != ? AND host = ?),
		? != '' AND EXISTS (SELECT 1 FROM passkeys WHERE user_id = users.id AND id != ? AND host = '')
		FROM users WHERE id = ? AND disabled = 0`, host, without, host, host, without, userID).Scan(&hasPassword, &sealed, &w.Passkey, &w.Untried)
	if err != nil {
		return w, mapNoRows(err)
	}
	if hasPassword && sealed != nil {
		_, err := v.s.Sealer.Open(totpSealAs, sealed)
		w.Password = err == nil
	}
	return w, nil
}

// Everyone lists the enabled users.
func (v View) Everyone() ([]int64, error) {
	return int64s(v.ctx, v.tx, `SELECT id FROM users WHERE disabled = 0`)
}

// Owners lists the enabled users who hold every permission and all collections.
func (v View) Owners() ([]int64, error) { return owners(v.ctx, v.tx) }
