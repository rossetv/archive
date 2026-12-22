package api

// HeldMail is a message from a sender not on the allow-list, waiting for an
// admin.
type HeldMail struct {
	ID         int64  `json:"id"`
	From       string `json:"from"`
	Subject    string `json:"subject"`
	Files      int    `json:"files"`
	ReceivedAt string `json:"received_at"`
}

// ActivityResponse answers GET /api/activity (perm view). Held is filled for
// callers with manage_settings only; Warnings as in MeResponse.
type ActivityResponse struct {
	Processing []DocumentRow `json:"processing"`
	NeedsLook  []DocumentRow `json:"needs_look"`
	// The totals count every such document, beyond the rows listed.
	ProcessingTotal int           `json:"processing_total"`
	NeedsLookTotal  int           `json:"needs_look_total"`
	Recent          []DocumentRow `json:"recent"`
	Held            []HeldMail    `json:"held"`
	Warnings        []HealthPart  `json:"warnings"`
}

// AcceptHeldRequest is the body of POST /api/held/{id}/accept (perm
// manage_settings): file the held mail as that user. POST /api/held/{id}/drop
// (perm manage_settings) discards it; both answer 204.
type AcceptHeldRequest struct {
	UserID int64 `json:"user_id"`
}

// AllowHeldRequest is the body of POST /api/held/{id}/allow (perm
// manage_settings): file the held mail as that user and add its sender to the
// allow-list for that user. It answers AllowHeldResponse.
type AllowHeldRequest struct {
	UserID int64 `json:"user_id"`
}

// AllowHeldResponse says how much held mail from the sender was filed, the
// chosen message included, and how much stays held because the sender check did
// not vouch for it.
type AllowHeldResponse struct {
	MailsFiled     int `json:"mails_filed,omitempty"`
	DocumentsFiled int `json:"documents_filed,omitempty"`
	HeldUnverified int `json:"held_unverified,omitempty"`
}
