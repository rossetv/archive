package api

// Invite is one invite link still waiting to be used.
type Invite struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Groups    []Ref  `json:"groups"`
	ExpiresAt string `json:"expires_at"`
	// Ended means the link no longer works; renewing the invite makes a new one.
	Ended bool `json:"ended,omitempty"`
	// By is who made the invite, which ends when that person is removed.
	By int64 `json:"by,omitempty"`
}

// InvitesResponse answers GET /api/invites (perm manage_users).
type InvitesResponse struct {
	Invites []Invite `json:"invites"`
}
