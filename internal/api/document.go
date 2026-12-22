package api

// FileInfo describes the stored original.
type FileInfo struct {
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	SizeBytes int64  `json:"size_bytes"`
}

// HistoryEntry is one change to a document. Kind is "created", "edit",
// "reread" or "reclassify". ByClaude marks changes Claude made for Who.
// CanUndo is false once undone or when a later edit replaced the value.
type HistoryEntry struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Field    string `json:"field,omitempty"`
	What     string `json:"what"`
	Who      string `json:"who"`
	ByClaude bool   `json:"by_claude"`
	At       string `json:"at"`
	Undone   bool   `json:"undone"`
	CanUndo  bool   `json:"can_undo"`
}

// DocumentResponse answers GET /api/documents/{id} (perm view), and is also
// the response of PATCH /api/documents/{id} and POST /api/history/{hid}/undo.
// Actions are the things the caller may do to this document: view, download,
// edit, trash, restore, delete_forever, rerun. InTrash is set for a trashed
// document (only restore and delete_forever then apply). Waiting is set while a
// plain-language collection rule could still claim the document, which until
// then is not shared through its collection.
type DocumentResponse struct {
	DocumentRow
	Note    string         `json:"note"`
	File    FileInfo       `json:"file_info"`
	InTrash bool           `json:"in_trash"`
	Waiting bool           `json:"waiting,omitempty"`
	TextCut bool           `json:"text_cut,omitempty"` // more text than is kept; the rest is not searchable
	Actions []string       `json:"actions"`
	History []HistoryEntry `json:"history"`
}

// TextResponse answers GET /api/documents/{id}/text?page&q (perm view).
// Page is 1-based and defaults to 1; TotalPages is the page count; with q,
// Ranges are [start, end) rune offsets into Text to highlight.
type TextResponse struct {
	Page       int      `json:"page"`
	TotalPages int      `json:"total_pages"`
	Text       string   `json:"text"`
	Ranges     [][2]int `json:"ranges"`
}

// PatchRequest is the body of PATCH /api/documents/{id} (perm edit). Absent
// fields are kept. Date "" clears the date. A SetRef with both fields empty
// clears the sender, type or person; a name not seen before creates it.
// Collection must be one the caller can see.
type PatchRequest struct {
	Title      *string  `json:"title,omitempty"`
	Date       *string  `json:"date,omitempty"`
	Sender     *SetRef  `json:"sender,omitempty"`
	Type       *SetRef  `json:"type,omitempty"`
	Person     *SetRef  `json:"person,omitempty"`
	Collection *int64   `json:"collection,omitempty"`
	Note       *string  `json:"note,omitempty"`
	AddTags    []SetRef `json:"add_tags,omitempty"`
	RemoveTags []int64  `json:"remove_tags,omitempty"`
}

// RerunRequest is the body of POST /api/documents/{id}/rerun (perm edit).
// What is "text" (read the pages again, then classify) or "classify".
// The response is the DocumentResponse, now processing.
type RerunRequest struct {
	What string `json:"what"`
}

// Other document endpoints without a JSON body:
//   - GET /api/documents/{id}/pages/{n}: the page as image/jpeg (perm view).
//   - GET /api/documents/{id}/download: the original as an attachment (perm download).
//   - POST /api/documents/{id}/trash: 204 (perm trash).
//   - POST /api/documents/{id}/restore: 204 (perm restore).
//   - DELETE /api/documents/{id}: 204, deletes for good (perm empty_trash,
//     step-up header X-Archive-Stepup holding StepupResponse.Token).
//   - POST /api/history/{hid}/undo: DocumentResponse (perm edit).
