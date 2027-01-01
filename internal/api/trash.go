package api

// TrashMove says who put a document in the Trash and when it goes. On a
// document Claude moved, MovedBy is the person it acted for. MovedByID is
// absent for a removed user and where ByArchive says that Archive chose another
// scan of the paper itself. GoesAt is when it is deleted for good: 30 days after
// MovedAt, or later for what Claude had moved while it still waited for a person.
type TrashMove struct {
	MovedBy   string `json:"moved_by"`
	MovedByID int64  `json:"moved_by_id,omitempty"`
	ByClaude  bool   `json:"by_claude"`
	ByArchive bool   `json:"by_archive,omitempty"`
	MovedAt   string `json:"moved_at"`
	GoesAt    string `json:"goes_at"`
}

// TrashFolder is the collection a trashed document came from: a name without an
// id where the caller does not see it.
type TrashFolder struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

// TrashRow is one trashed document. DaysLeft counts the days to GoesAt. Cause is
// "locked" for a PDF whose file needs a password, and is not given to Claude.
type TrashRow struct {
	ID         int64       `json:"id"`
	Title      string      `json:"title"`
	Date       string      `json:"date,omitempty"`
	Sender     *Ref        `json:"sender,omitempty"`
	Type       *Ref        `json:"type,omitempty"`
	Photo      bool        `json:"photo"`
	Cause      string      `json:"cause,omitempty"`
	Collection TrashFolder `json:"collection"`
	TrashMove
	DaysLeft int `json:"days_left"`
}

// TrashResponse answers GET /api/trash (perm trash, restore or empty_trash;
// scoped). Total counts every trashed document the caller can see, which can be
// more than the rows listed; it is left out when the Trash is empty. Seen is
// handed back to empty what was listed.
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
