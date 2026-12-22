package api

// TrashRow is one trashed document. DaysLeft is null when a person must empty
// it (Claude moved it); otherwise days until deleted for good.
type TrashRow struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Date     string `json:"date,omitempty"`
	Sender   *Ref   `json:"sender,omitempty"`
	Type     *Ref   `json:"type,omitempty"`
	Photo    bool   `json:"photo"`
	MovedBy  string `json:"moved_by"`
	ByClaude bool   `json:"by_claude"`
	MovedAt  string `json:"moved_at"`
	DaysLeft *int   `json:"days_left"`
}

// TrashResponse answers GET /api/trash (perm trash or restore; scoped).
// Total counts every trashed document the caller can see, which can be more
// than the rows listed; it is left out when the Trash is empty.
// Seen is sent only to a request with the header X-Archive-Trash-Seen, which
// hands it back to empty what was listed; without the header a cookie keeps it.
type TrashResponse struct {
	Documents []TrashRow `json:"documents"`
	Total     int        `json:"total,omitempty"`
	Seen      string     `json:"seen,omitempty"`
}

// EmptyTrashRequest is the body of POST /api/trash/empty.
type EmptyTrashRequest struct {
	Seen string `json:"seen,omitempty"`
}

// EmptyTrashResponse answers POST /api/trash/empty (perm empty_trash, step-up
// header X-Archive-Stepup): how many documents were deleted for good.
type EmptyTrashResponse struct {
	Count int `json:"count"`
}
