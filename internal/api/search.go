package api

import "github.com/rossetv/archive/internal/understand"

// SearchReadResponse answers GET /api/search/read (perm view), which takes the
// filters set by hand as the document list does and what was typed as q: the
// ways of reading it, and up to three documents of the first. There are none
// where the first is by meaning. Meaning says whether search by meaning is set
// up.
type SearchReadResponse struct {
	understand.Reading
	Documents []DocumentRow `json:"documents"`
	Meaning   bool          `json:"meaning"`
}

// SearchCloseRequest is the body of POST /api/search/close (perm view): the
// Ask of a reading. The address takes the list's filters, and q only where the
// list has documents with the words, which are then left out.
type SearchCloseRequest struct {
	Text string `json:"text"`
}

// SearchCloseResponse holds the documents closest in meaning, nearest first,
// ten at most. State is "ok", "off" (not set up) or "silent" (no answer).
// Facets are those of the documents, given only where there was no q.
type SearchCloseResponse struct {
	State     string          `json:"state"`
	Documents []DocumentRow   `json:"documents"`
	Facets    *FacetsResponse `json:"facets,omitempty"`
}
