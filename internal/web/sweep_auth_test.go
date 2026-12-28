package web

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

// authSweepCall builds a request as Sam with a JSON body.
func authSweepCall(method, path, body string) func(*sweepFixture) *http.Request {
	return func(f *sweepFixture) *http.Request {
		r := f.as(f.Sam, method, path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		return r
	}
}

// alexPasskey gives Alex a passkey named so a leak shows, and returns its id.
func alexPasskey(f *sweepFixture) string {
	var id int64
	ctx := context.Background()
	_ = f.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO passkeys (user_id, credential_id, public_key, name, created_at)
			VALUES (?, 'alex-cred', 'k', 'Alex security key', 1)`, f.Alex); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id FROM passkeys WHERE credential_id = 'alex-cred'`).Scan(&id)
	})
	return strconv.FormatInt(id, 10)
}

// givenAPasskey calls after Sam has a way to sign in, so changing how takes proof.
func givenAPasskey(call func(*sweepFixture) *http.Request) func(*sweepFixture) *http.Request {
	return func(f *sweepFixture) *http.Request {
		samPasskeys(f, `INSERT OR IGNORE INTO passkeys (user_id, credential_id, public_key, name, created_at) VALUES (?, 'sam-cred', 'k', 'Sam phone', 1)`)
		return call(f)
	}
}

// lateWithNoWayIn calls while Sam still has no way to sign in, over an hour after signing in.
func lateWithNoWayIn(call func(*sweepFixture) *http.Request) func(*sweepFixture) *http.Request {
	return func(f *sweepFixture) *http.Request {
		samPasskeys(f, `DELETE FROM passkeys WHERE user_id = ?`)
		samPasskeys(f, `UPDATE sessions SET created_at = created_at - 3601 WHERE user_id = ?`)
		return call(f)
	}
}

func samPasskeys(f *sweepFixture, query string) {
	_ = f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(query, f.Sam)
		return err
	})
}

const badReq = http.StatusBadRequest

// sweepAuth has one row per auth route; see sweepCase.
var sweepAuth = []sweepCase{
	{Route: "GET /api/setup/{token}", Allow: []int{200}, Leaks: []string{`"valid":true`}, Call: authSweepCall("GET", "/api/setup/nope", "")},
	{Route: "POST /api/setup", Allow: []int{http.StatusConflict}, Call: authSweepCall("POST", "/api/setup",
		`{"token":"nope","name":"Mallory","email":"mallory@example.com","method":"password","password":"long enough password","public_url":"https://archive.example.com"}`)},
	{Route: "GET /api/invites/{token}", Allow: []int{200}, Leaks: []string{`"valid":true`}, Call: authSweepCall("GET", "/api/invites/nope", "")},
	{Route: "POST /api/invites/{token}/accept", Call: authSweepCall("POST", "/api/invites/nope/accept", `{"method":"passkey"}`)},
	{Route: "POST /api/recovery/{token}", Call: authSweepCall("POST", "/api/recovery/nope", "")},
	{Route: "GET /api/passkey-link/{token}", Call: authSweepCall("GET", "/api/passkey-link/nope", "")},
	{Route: "POST /api/passkey-link/{token}", Call: authSweepCall("POST", "/api/passkey-link/nope", "")},
	{Route: "GET /api/login/next", Allow: []int{200}, Leaks: []string{"evil.example"}, Call: authSweepCall("GET", "/api/login/next?next=//evil.example/x", "")},
	{Route: "POST /api/login/password", Allow: []int{badReq}, Call: authSweepCall("POST", "/api/login/password", `{}`)},
	{Route: "POST /api/login/code", Allow: []int{http.StatusUnauthorized}, Call: authSweepCall("POST", "/api/login/code", `{"ticket":"!!","code":"123456"}`)},
	{Route: "POST /api/login/passkey/begin", Allow: []int{200, http.StatusConflict}, Call: authSweepCall("POST", "/api/login/passkey/begin", "")},
	{Route: "POST /api/login/passkey/finish", Allow: []int{http.StatusUnauthorized}, Call: authSweepCall("POST", "/api/login/passkey/finish", `{"ceremony":"nope","credential":{}}`)},
	{Route: "GET /api/passkeys", Allow: []int{200}, Call: func(f *sweepFixture) *http.Request {
		alexPasskey(f)
		return f.as(f.Sam, "GET", "/api/passkeys", nil)
	}},
	{Route: "POST /api/passkeys/begin", Allow: []int{http.StatusForbidden, http.StatusConflict}, Call: authSweepCall("POST", "/api/passkeys/begin", "")},
	{Route: "POST /api/passkeys/finish", Allow: []int{badReq}, Call: authSweepCall("POST", "/api/passkeys/finish", `{"ceremony":"nope","credential":{}}`)},
	{Route: "DELETE /api/passkeys/{id}", Allow: []int{http.StatusForbidden}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", "/api/passkeys/"+alexPasskey(f), nil)
	}},
	{Route: "POST /api/totp/confirm", Allow: []int{badReq}, Call: authSweepCall("POST", "/api/totp/confirm", `{"code":"123456"}`)},
	{Route: "POST /api/stepup/begin", Allow: []int{http.StatusConflict}, Call: authSweepCall("POST", "/api/stepup/begin", `{"action":"empty_trash"}`)},
	{Route: "POST /api/stepup/finish", Allow: []int{badReq}, Call: authSweepCall("POST", "/api/stepup/finish", `{"ceremony":"nope","credential":{}}`)},
	// The late rows come last: they leave Sam with no passkey, as the rows above expect.
	{Route: "POST /api/totp/begin", Allow: []int{http.StatusForbidden}, Call: givenAPasskey(authSweepCall("POST", "/api/totp/begin", ""))},
	{Route: "PUT /api/password", Allow: []int{http.StatusForbidden}, Call: givenAPasskey(authSweepCall("PUT", "/api/password", `{"password":"a long enough password"}`))},
	{Route: "POST /api/totp/begin", Allow: []int{http.StatusForbidden}, Call: lateWithNoWayIn(authSweepCall("POST", "/api/totp/begin", ""))},
	{Route: "PUT /api/password", Allow: []int{http.StatusForbidden}, Call: lateWithNoWayIn(authSweepCall("PUT", "/api/password", `{"password":"a long enough password"}`))},
}
