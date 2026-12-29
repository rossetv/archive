package api

// TrashMove says who put a document in the Trash and when it goes. On a
// document Claude moved, MovedBy is the person it acted for, and AgreedAt and
// AgreedBy are set once a person agreed that it may go; AgreedBy and MovedByID
// are absent for a removed user. GoesAt is when it is deleted for good, absent
// while Claude's move waits for a person.
type TrashMove struct {
	MovedBy   string `json:"moved_by"`
	MovedByID int64  `json:"moved_by_id,omitempty"`
	ByClaude  bool   `json:"by_claude"`
	MovedAt   string `json:"moved_at"`
	AgreedAt  string `json:"agreed_at,omitempty"`
	AgreedBy  string `json:"agreed_by,omitempty"`
	GoesAt    string `json:"goes_at,omitempty"`
}

// TrashFolder is the collection a trashed document came from: a name without an
// id where the caller does not see it.
type TrashFolder struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

// TrashRow is one trashed document. DaysLeft counts the days to GoesAt and is
// null where there is none.
type TrashRow struct {
	ID         int64       `json:"id"`
	Title      string      `json:"title"`
	Date       string      `json:"date,omitempty"`
	Sender     *Ref        `json:"sender,omitempty"`
	Type       *Ref        `json:"type,omitempty"`
	Photo      bool        `json:"photo"`
	Collection TrashFolder `json:"collection"`
	TrashMove
	DaysLeft *int `json:"days_left"`
}

// TrashResponse answers GET /api/trash (perm trash, restore or empty_trash;
// scoped). Total counts every trashed document the caller can see, which can be
// more than the rows listed; it is left out when the Trash is empty. Waiting
// counts, over the same, those Claude moved that nobody has agreed to.
// Seen is handed back to empty what was listed.
type TrashResponse struct {
	Documents []TrashRow `json:"documents"`
	Total     int        `json:"total,omitempty"`
	Waiting   int        `json:"waiting"`
	Seen      string     `json:"seen,omitempty"`
}

// TrashIDsRequest is the body of POST /api/trash/agree and
// POST /api/trash/ask-again: 1 to 1000 documents.
type TrashIDsRequest struct {
	IDs []int64 `json:"ids"`
}

// TrashAgreeResponse answers POST /api/trash/agree (perm trash): the documents
// now agreed to, and when they go; GoesAt is absent when there are none. Only
// documents the caller sees, that Claude moved and nobody had agreed to, are
// among them.
type TrashAgreeResponse struct {
	IDs    []int64 `json:"ids"`
	GoesAt string  `json:"goes_at,omitempty"`
}

// TrashAskAgainResponse answers POST /api/trash/ask-again (perm trash): the
// documents whose agreement was taken back.
type TrashAskAgainResponse struct {
	IDs []int64 `json:"ids"`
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
