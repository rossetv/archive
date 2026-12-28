package api

// HealthPart is the state of one part of Archive.
// Key is one of email, ai, claude, users, collections, signin, rules,
// taxonomy, log. State is ok, warn, bad or info. Link is the web route that fixes it.
type HealthPart struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Summary string `json:"summary"`
	// Explain is a second fixed sentence: what it means and what happens meanwhile.
	Explain string `json:"explain,omitempty"`
	// Fault names a failure the client should treat specially: needs_password.
	Fault string `json:"fault,omitempty"`
	Link  string `json:"link"`
	// At is the time (RFC 3339) of the event the summary tells of, when it tells of one.
	At string `json:"at,omitempty"`
	// Count is how many passkeys are in use, on the signin part alone.
	Count int `json:"count,omitempty"`
}

// User is the signed-in person.
type User struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Email    string   `json:"email"`
	Initials string   `json:"initials"`
	Groups   []string `json:"groups"`
}

// MeResponse answers GET /api/me (any signed-in user).
// Perms are authz names: view, download, upload, edit, trash, restore,
// empty_trash, manage_settings, manage_users. Collections are the ones the
// person can see. Mode is "own" or "sso". Warnings are the parts in a bad
// state, shown only to people who can manage settings; ActivityCount is
// the number of documents needing a look, for those who may edit, plus held
// mail for those who see it, plus the rules needing a person, for those who
// may change them. Recovery is true in a recovery session, which may fix
// sign-in and nothing else. NeedsMethod is true in own mode when the caller
// has no way to sign in again and this session may still add one.
type MeResponse struct {
	User           User         `json:"user"`
	Perms          []string     `json:"perms"`
	AllCollections bool         `json:"all_collections"`
	Collections    []Ref        `json:"collections"`
	Mode           string       `json:"mode"`
	Warnings       []HealthPart `json:"warnings"`
	ActivityCount  int          `json:"activity_count"`
	Recovery       bool         `json:"recovery,omitempty"`
	// LinkSession is true when an admin's passkey link started the session.
	LinkSession bool `json:"link_session,omitempty"`
	NeedsMethod bool `json:"needs_method,omitempty"`
	// TrashDays is how long a document stays in the Trash once it is to go.
	TrashDays int `json:"trash_days"`
	// Attributes are those on that the caller hears of, in order.
	Attributes []Attribute `json:"attributes,omitempty"`
}

// SessionInfo is one sign-in of the caller.
type SessionInfo struct {
	ID         int64  `json:"id"`
	Current    bool   `json:"current"`
	Device     string `json:"device"`
	IP         string `json:"ip"`
	CreatedAt  string `json:"created_at"`
	LastSeenAt string `json:"last_seen_at"`
}

// SessionsResponse answers GET /api/sessions (any signed-in user; own
// sessions only). DELETE /api/sessions/{id} ends one (204). POST /api/logout
// ends the current one (204), and POST /api/sessions/revoke-others (no body)
// every one but the current (204). POST /api/logout/cache (anyone) has the
// browser empty its cache (204), which can hold the answer back for minutes.
type SessionsResponse struct {
	Sessions []SessionInfo `json:"sessions"`
}
