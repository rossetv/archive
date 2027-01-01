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
	// Answer and Left are of an answer to which of two scans to keep, an entry on
	// both papers: "new", "old" or "both", and CopyAnswerResponse.Left.
	Answer string `json:"answer,omitempty"`
	Left   bool   `json:"left,omitempty"`
}

// KeptScan answers GET /api/documents/{id}/kept (perm view). Dropped is set for
// a paper of the caller's own that Archive dropped, keeping another scan, and
// Kept is that scan, absent where the caller may not see it. Every other paper,
// and an id no paper has, is answered with neither.
type KeptScan struct {
	Dropped bool  `json:"dropped,omitempty"`
	Kept    int64 `json:"kept,omitempty"`
}

// DocumentResponse answers GET /api/documents/{id} (perm view), and is also
// the response of PATCH /api/documents/{id} and POST /api/history/{hid}/undo.
// Actions are the things the caller may do to this document: view, download,
// edit, trash, restore, delete_forever, rerun. InTrash is set for a trashed
// document, which Trash then tells of (only restore and delete_forever apply).
// Waiting is set while a plain-language collection rule could still claim the
// document, which until then is not shared through its collection.
type DocumentResponse struct {
	DocumentRow
	Note    string         `json:"note"`
	File    FileInfo       `json:"file_info"`
	InTrash bool           `json:"in_trash"`
	Waiting bool           `json:"waiting,omitempty"`
	TextCut bool           `json:"text_cut,omitempty"` // more text than is kept; the rest is not searchable
	Actions []string       `json:"actions"`
	History []HistoryEntry `json:"history"`
	Trash   *TrashMove     `json:"trash,omitempty"`
	// Wrote names the history entries a PATCH or "no date" wrote, so that an
	// Undo takes back those alone. Absent where it wrote none.
	Wrote []int64 `json:"wrote,omitempty"`
	// Attributes holds the values of the added attributes. SeeAll counts, by
	// key, the documents that share a value of one name or an account.
	Attributes []AttributeValue `json:"attributes,omitempty"`
	SeeAll     map[string]int   `json:"see_all,omitempty"`
	// FiledAlong is set for an editor while documents filed along with the last
	// answer about this one's date or account still are.
	FiledAlong *FiledAlong `json:"filed_along,omitempty"`
	// SecondCopy is set while a question of which of two scans to keep is open
	// about it, for who may answer.
	SecondCopy *SecondCopy `json:"second_copy,omitempty"`
	// Kept is set while the document is in the Trash as the scan such an answer
	// dropped: the scan kept instead, for who may see that one.
	Kept int64 `json:"kept,omitempty"`
	// Stayed is set on the answer to an Undo of such an answer where this scan,
	// the kept one, stays in the other one's collection, something having been
	// changed on it since.
	Stayed bool `json:"stayed,omitempty"`
}

// FiledAlong is what a person's answer settled beside its own document: how a
// date printed in figures alone, such as 04/02/2022, is read, or where the
// sender prints the account. Others counts the sender's other documents, of those
// the caller sees, that waited only for the same question, print its answer in the
// same form or place, and were filed with it. POST /api/bulk/{batch}/undo takes
// back all of it: the answer, those documents and what later ones would be read
// by. With ?except= and the document's id it leaves the answer's own document as
// it is.
type FiledAlong struct {
	// DayFirst is how the dates were read, absent where accounts were too.
	DayFirst *bool  `json:"day_first,omitempty"`
	Others   int    `json:"others"`
	Batch    string `json:"batch"`
	// Against is set while the document's own date reads the other way, or while
	// it is on another account than the answer gave.
	Against bool `json:"against,omitempty"`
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

// SizesResponse answers GET /api/documents/{id}/sizes (perm view): one entry
// for every page, in order. It carries an ETag, as a page picture does.
type SizesResponse struct {
	Pages []PageSize `json:"pages"`
}

// PageSize is the shape of a page as it is displayed: only the ratio of W to H
// means anything, and both are 0 when it cannot be told. Text is the number of
// characters of text held for the page.
type PageSize struct {
	W    int `json:"w"`
	H    int `json:"h"`
	Text int `json:"text"`
}

// MatchesResponse answers GET /api/documents/{id}/matches?q (perm view): the
// pages whose text holds any word of q, in order.
type MatchesResponse struct {
	Pages []int `json:"pages"`
}

// PatchRequest is the body of PATCH /api/documents/{id} (perm edit). Absent
// fields are kept. Date "" clears the date. A SetRef with both fields empty
// clears the sender or type; a name not seen before creates it. People is the
// whole set the document names, [] for nobody, and comes without add_people and
// remove_people. It needs seen.people, [] where nobody was shown, else it is a
// 400, so that nobody is dropped unseen. Collection must be one the caller can
// see.
type PatchRequest struct {
	Title        *string   `json:"title,omitempty"`
	Date         *string   `json:"date,omitempty"`
	Sender       *SetRef   `json:"sender,omitempty"`
	Type         *SetRef   `json:"type,omitempty"`
	People       *[]SetRef `json:"people,omitempty"`
	AddPeople    []SetRef  `json:"add_people,omitempty"`
	RemovePeople []int64   `json:"remove_people,omitempty"`
	Collection   *int64    `json:"collection,omitempty"`
	Note         *string   `json:"note,omitempty"`
	AddTags      []SetRef  `json:"add_tags,omitempty"`
	RemoveTags   []int64   `json:"remove_tags,omitempty"`
	// Attributes changes added attributes, by key.
	Attributes map[string]AttributeChange `json:"attributes,omitempty"`
	// Confirm also settles a document that needs a look, when the change leaves
	// nothing else to ask; all of it is saved or none.
	Confirm bool `json:"confirm,omitempty"`
	// Seen is what the person was looking at: a value that differs by now, or
	// with Confirm a document that no longer needs a look, refuses the whole
	// request with 409 {error, document}.
	Seen *Seen `json:"seen,omitempty"`
}

// Seen holds values as a person saw them; absent fields are not compared, and
// "" means none. Sender, type and people are names; the order of people does not
// matter.
type Seen struct {
	Title      *string   `json:"title,omitempty"`
	Date       *string   `json:"date,omitempty"`
	Sender     *string   `json:"sender,omitempty"`
	Type       *string   `json:"type,omitempty"`
	People     *[]string `json:"people,omitempty"`
	Collection *int64    `json:"collection,omitempty"`
	// Attributes holds, by key, the text that was shown.
	Attributes map[string]string `json:"attributes,omitempty"`
}

// RerunRequest is the body of POST /api/documents/{id}/rerun (perm edit).
// What is "text" (read the pages again, then classify) or "classify".
// The response is the DocumentResponse, now processing.
type RerunRequest struct {
	What string `json:"what"`
}

// ReviewResponse answers GET /api/documents/{id}/review (perm view): what a
// person has to settle on a document that needs a look, in the order to ask.
// For a document that needs none, cause is "" and doubts is empty. Cause and
// can_retry are those of DocumentRow. The documents to go through, newest
// first, are GET /api/documents?status=needs&sort=added.
type ReviewResponse struct {
	Cause    string  `json:"cause"`
	CanRetry bool    `json:"can_retry"`
	Reason   string  `json:"reason"`
	Doubts   []Doubt `json:"doubts"`
	// Copy is the question of which of two scans to keep, asked before the doubts.
	Copy *CopyQuestion `json:"copy,omitempty"`
}

// Doubt is one thing to settle. Field is "title", "date", "sender", "type",
// "person", or "read" for a page that could not be read, which Page names.
// Guess is the value the document has now, null when it has none; a date is
// YYYY-MM-DD and the others are names. Others are what else it could be.
// For "person" (who the document is about) guess is null and People holds
// everyone it names now, to offer together and then each; others are then
// people it does not name.
type Doubt struct {
	Field  string      `json:"field"`
	Why    string      `json:"why"`
	Guess  *Candidate  `json:"guess"`
	People []Candidate `json:"people,omitzero"`
	Others []Candidate `json:"others"`
	Page   int         `json:"page,omitempty"`
	// Apart is set for an editor where IDs printed on the document belong to
	// different accounts, so that no save puts them on one.
	Apart bool `json:"apart,omitempty"`
	// Clearer is set where clearer words are ready for the rule behind the
	// question, for a reader who may change settings.
	Clearer *RuleOffer `json:"clearer,omitempty"`
}

// Candidates are all the values the doubt holds, to be changed in place.
func (d *Doubt) Candidates() []*Candidate {
	var all []*Candidate
	if d.Guess != nil {
		all = append(all, d.Guess)
	}
	for _, list := range [][]Candidate{d.People, d.Others} {
		for i := range list {
			all = append(all, &list[i])
		}
	}
	return all
}

// Why a candidate has no box.
const (
	// NotPrinted is on a value that need not stand on the paper (a title, type,
	// tag, note or other list value) and was worked out from the whole of it: no
	// words of the paper were given for it, and none of its pages names it.
	NotPrinted = "not_printed"
	// Scanned is on a value found on a page whose words have no known place.
	Scanned = "scan"
)

// Candidate is a value a field could take. Page is the page it is printed on
// and Box where on that page, each absent when not known.
type Candidate struct {
	Value string `json:"value"`
	// ID is the account's ID in Value, on a choice of an account.
	ID   string `json:"id,omitempty"`
	Page int    `json:"page,omitempty"`
	Box  *Box   `json:"box,omitempty"`
	// Place is NotPrinted or Scanned, else absent: with a Page and no Box, the
	// value is on that page and its place there is not known; without a Page,
	// nobody knows where it was read.
	Place string `json:"place,omitempty"`
	// Printed is the value as the page words it.
	Printed string `json:"-"`
}

// Box is a part of a page image, in fractions of its width and height from the
// top left.
type Box struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Other document endpoints without a JSON body:
//   - GET /api/documents/{id}/thumb: the top of the first page as image/jpeg,
//     480 px wide, or 240 with ?w=240 (any other w is a 400); 204 when the file
//     gives no picture (perm view).
//   - GET /api/documents/{id}/pages/{n}: the page as image/jpeg, or with
//     ?size=large zoomed, or with ?w=480, 800, 1200, 1600 or 2400 that wide (any
//     other w is a 400; w wins over size). A page too large for that many
//     pixels, or a photo smaller than it, comes narrower (perm view).
//   - GET /api/documents/{id}/download: the original as an attachment (perm download).
//   - POST /api/documents/{id}/trash: 204 (perm trash).
//   - POST /api/documents/{id}/restore: 204 (perm restore).
//   - DELETE /api/documents/{id}: 204, deletes for good (perm empty_trash,
//     step-up header X-Archive-Stepup holding StepupResponse.Token).
//   - POST /api/history/{hid}/undo: DocumentResponse (perm edit).
