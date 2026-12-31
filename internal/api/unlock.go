package api

// UnlockRequest is the body of POST /api/documents/{id}/unlock (perm edit).
type UnlockRequest struct {
	Password string `json:"password"`
}

// UnlockResponse answers POST /api/documents/{id}/unlock and GET
// /api/unlocks/{try} (perm edit; 404 for another person's try or an unknown one).
type UnlockResponse struct {
	// Try is set while the work is still going, to be asked for again; nothing
	// else is set then.
	Try      string  `json:"try,omitempty"`
	Unlocked bool    `json:"unlocked"` // this paper
	Opened   []int64 `json:"opened"`   // every paper opened, this one included
	// Left counts the locked papers this person may edit that are still locked,
	// this one included, and Stuck those of them the password fits but whose
	// copy failed, of which ThisStuck says this paper is one.
	Left      int  `json:"left"`
	Stuck     int  `json:"stuck"`
	ThisStuck bool `json:"this_stuck"`
}

// PDFPasswordsResponse answers GET /api/me/pdf-passwords: the caller's
// remembered passwords for locked PDFs, latest used first. DELETE
// /api/me/pdf-passwords/{id} forgets one (204, or 404 for another person's).
type PDFPasswordsResponse struct {
	Passwords []PDFPassword `json:"passwords"`
}

// PDFPassword is one remembered password, which is never shown.
type PDFPassword struct {
	ID int64 `json:"id"`
	// From names the senders of the papers it opened, "Acme Ltd" or "Acme Ltd
	// and 2 more", and File, where From is "", one of their files.
	From       string `json:"from"`
	File       string `json:"file"`
	Opened     int    `json:"opened"`
	LastOpened string `json:"last_opened"` // RFC 3339
}
