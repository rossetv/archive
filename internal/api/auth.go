package api

import "encoding/json"

// SetupInfoResponse answers GET /api/setup/{token} (no sign-in): whether the
// first-run link is still good.
type SetupInfoResponse struct {
	Valid     bool   `json:"valid"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// SetupRequest is the body of POST /api/setup (no sign-in, valid token):
// creates the first admin. Method is "passkey" or "password"; Password is
// required for "password" (it is then followed by an authenticator code),
// write-only and never in any response. PublicURL is the address people
// reach Archive at; it is saved with the setup. It may be left out only when
// one is already saved.
type SetupRequest struct {
	Token     string `json:"token"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Method    string `json:"method"`
	Password  string `json:"password,omitempty"`
	PublicURL string `json:"public_url,omitempty"`
}

// EnrolResponse answers POST /api/setup and POST /api/invites/{token}/accept:
// the person is signed in and must finish the chosen method with
// POST /api/passkeys/finish (Passkey set) or POST /api/totp/confirm (TOTP set).
type EnrolResponse struct {
	Passkey *PasskeyBeginResponse `json:"passkey,omitempty"`
	TOTP    *TOTPBeginResponse    `json:"totp,omitempty"`
}

// InviteInfoResponse answers GET /api/invites/{token} (no sign-in).
type InviteInfoResponse struct {
	Valid     bool   `json:"valid"`
	Name      string `json:"name,omitempty"`
	Email     string `json:"email,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// PasskeyLinkInfoResponse answers GET /api/passkey-link/{token}: whose a live
// link is, and whether the caller is signed in as someone else.
type PasskeyLinkInfoResponse struct {
	Name            string `json:"name"`
	SignedInAsOther bool   `json:"signed_in_as_other"`
}

// InviteAcceptRequest is the body of POST /api/invites/{token}/accept (no
// sign-in). Method is "passkey" or "password"; Password is required for
// "password", write-only and never in any response.
type InviteAcceptRequest struct {
	Method   string `json:"method"`
	Password string `json:"password,omitempty"`
}

// PasswordLoginRequest is the body of POST /api/login/password (no sign-in;
// locks out after repeated failures).
type PasswordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// CodeLoginRequest is the body of POST /api/login/code (no sign-in), the
// second step with the ticket from LoginResponse.
type CodeLoginRequest struct {
	Ticket string `json:"ticket"`
	Code   string `json:"code"`
}

// PasswordChangeRequest is the body of PUT /api/password (signed in, fresh
// sign-in needed; a recovery session may use it). The new password then needs
// an authenticator code from POST /api/totp/confirm before it can sign in.
// The answer is 204.
type PasswordChangeRequest struct {
	Password string `json:"password"`
}

// LoginResponse answers the login calls, and POST /api/recovery/{token} (no
// body, no sign-in; the one-time link from the recover command), which sets a
// recovery session cookie and answers Next "done". Next is "code" (with Ticket) or
// "done" (the session cookie is set).
type LoginResponse struct {
	Next   string `json:"next"`
	Ticket string `json:"ticket,omitempty"`
}

// PasskeyBeginResponse answers POST /api/login/passkey/begin (no body, no
// sign-in), POST /api/passkeys/begin and POST /api/stepup/begin (signed in).
// Options is the WebAuthn options object for the browser. When the caller
// already has a passkey, POST /api/passkeys/begin also needs a step-up grant
// for "add_passkey" in the X-Archive-Stepup header; the first passkey needs
// a fresh sign-in instead.
type PasskeyBeginResponse struct {
	Ceremony string          `json:"ceremony"`
	Options  json.RawMessage `json:"options"`
}

// PasskeyFinishRequest is the body of POST /api/login/passkey/finish,
// POST /api/passkeys/finish and POST /api/stepup/finish. Credential is the
// WebAuthn result; Name labels a new passkey. Login answers LoginResponse,
// passkeys answer 204, step-up answers StepupResponse.
type PasskeyFinishRequest struct {
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
	Name       string          `json:"name,omitempty"`
}

// StepupBeginRequest is the body of POST /api/stepup/begin (signed in): the
// one action the grant is for, "empty_trash", "delete_forever:<id>" or
// "add_passkey". The server also sets a nonce cookie the grant is bound to.
type StepupBeginRequest struct {
	Action string `json:"action"`
}

// StepupResponse answers POST /api/stepup/finish: a single-use grant for the
// begun action, valid 120 s. Send Token in the X-Archive-Stepup header of the
// destructive call.
type StepupResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// Passkey is one of the caller's passkeys.
type Passkey struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	AddedAt    string `json:"added_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// PasskeysResponse answers GET /api/passkeys (any signed-in user).
// DELETE /api/passkeys/{id} removes one (204).
type PasskeysResponse struct {
	Passkeys []Passkey `json:"passkeys"`
}

// TOTPBeginResponse answers POST /api/totp/begin (signed in): the one-time
// enrolment secret and its otpauth URI for the QR code.
type TOTPBeginResponse struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

// TOTPConfirmRequest is the body of POST /api/totp/confirm (204).
type TOTPConfirmRequest struct {
	Code string `json:"code"`
}
