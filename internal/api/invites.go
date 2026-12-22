package api

// Invite is one invite link still waiting to be used.
type Invite struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Groups    []Ref  `json:"groups"`
	ExpiresAt string `json:"expires_at"`
}

// InvitesResponse answers GET /api/invites (perm manage_users).
type InvitesResponse struct {
	Invites []Invite `json:"invites"`
}
