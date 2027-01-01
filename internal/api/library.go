package api

// Via says how a document came in. How is "email", "upload" or "claude";
// From and Subject are set for email, By for upload, For for claude.
type Via struct {
	How     string `json:"how"`
	From    string `json:"from,omitempty"`
	Subject string `json:"subject,omitempty"`
	By      string `json:"by,omitempty"`
	For     string `json:"for,omitempty"`
}

// Match is a highlighted line of matching text. Ranges are [start, end)
// offsets in runes into Text.
type Match struct {
	Text   string   `json:"text"`
	Ranges [][2]int `json:"ranges"`
	Page   int      `json:"page"`
	// More is a second line, of the same page.
	More *Line `json:"more,omitempty"`
	// Quote is set where Text is a passage close in meaning, with nothing marked.
	Quote bool `json:"quote,omitempty"`
}

// Line is one line of a document, with [start, end) rune ranges to mark.
type Line struct {
	Text   string   `json:"text"`
	Ranges [][2]int `json:"ranges"`
}

// DocumentRow is one document in a list: Library, arrivals, Activity.
// Title is empty until the document has been read. Status is "ready",
// "processing" or "needs". Step (0-3: reading, text, classifying, filing)
// is set while processing, and Queued when no job of it runs just then; Reason and
// Fix ("date", "sender", "retry", ...) when the status is needs. Photo is true for
// an image source.
type DocumentRow struct {
	ID         int64  `json:"id"`
	Title      string `json:"title,omitempty"`
	Date       string `json:"date,omitempty"`
	Sender     *Ref   `json:"sender,omitempty"`
	Type       *Ref   `json:"type,omitempty"`
	People     []Ref  `json:"people"`
	Collection Ref    `json:"collection"`
	Tags       []Ref  `json:"tags"`
	Pages      int    `json:"pages"`
	Status     string `json:"status"`
	Step       *int   `json:"step,omitempty"`
	Queued     bool   `json:"queued,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Fix        string `json:"fix,omitempty"`
	// Cause says why a document needs a look: "copy" (which of two scans to
	// keep, for who may answer; also on a paper whose status is "ready"), "doubt", "no_date", "no_sender",
	// "no_collection", "unread_pages", "no_text", "no_key", "key_refused",
	// "no_credit", "ai_down", "ai_refused", "too_large", "locked",
	// "unreadable" or "failed". "locked" is also on a paper whose status is "ready":
	// one filed as it is, whose file still needs a password. It waits for nothing, so
	// its review has no cause, no count has it, and no password is tried on it.
	// Claude is not given it there. CanRetry is set when reading it again may help.
	Cause    string `json:"cause,omitempty"`
	CanRetry bool   `json:"can_retry,omitempty"`
	// Waits is set while it waits for someone else to answer a question about it.
	Waits bool `json:"waits,omitempty"`
	// Retried is set once a person has had its unread pages read again.
	Retried   bool   `json:"retried,omitempty"`
	Photo     bool   `json:"photo"`
	File      string `json:"file"`
	SizeBytes int64  `json:"size_bytes"`
	Via       Via    `json:"via"`
	AddedAt   string `json:"added_at"`
	Match     *Match `json:"match,omitempty"`
	// URL is the document's web address, set only in answers to Claude.
	URL string `json:"url,omitempty"`
	// Own is the value of the one attribute that shows on rows.
	Own *AttributeValue `json:"own,omitempty"`
	// Amount is what the ready-made Amount attribute holds, if it holds anything.
	Amount *AmountValue `json:"amount,omitempty"`
}

// DocumentsResponse answers GET /api/documents (perm view; scoped to the
// caller's collections). Query: q, year, from, to (YYYY-MM-DD), date (only
// "none": documents with no date of their own), sender[],
// type[], tag[], person[], collection[] (ids), status[] (ready, processing,
// needs), sort (best, newest, oldest, added, title; best only with q and the
// default then), cursor (the previous NextCursor), limit. Rows with q carry a
// Match. NextCursor is empty on the last page. An added attribute filters by
// its key: account=12 or a14=3 (repeatable) for a value's id, due.from and
// due.to for a date or an amount.
type DocumentsResponse struct {
	Documents  []DocumentRow `json:"documents"`
	Total      int           `json:"total"`
	Sort       string        `json:"sort"`
	NextCursor string        `json:"next_cursor"`
}

// IDsResponse answers GET /api/documents/ids (perm view), which takes the
// document list's query and sort: the ids of the matches the caller may see, in
// the list's order and at most 500, and how many match in all.
type IDsResponse struct {
	IDs   []int64 `json:"ids"`
	Total int     `json:"total"`
}

// FacetValue is one choice in a filter facet. Value is what to send in the
// query (an id, a year or a status); Count ignores the facet's own selection.
type FacetValue struct {
	Value string `json:"value"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// FacetsResponse answers GET /api/facets (perm view) with the same query as
// the document list. FirstDate and LastDate bound the matching documents.
type FacetsResponse struct {
	Total      int          `json:"total"`
	Status     []FacetValue `json:"status"`
	Year       []FacetValue `json:"year"`
	Type       []FacetValue `json:"type"`
	Person     []FacetValue `json:"person"`
	Sender     []FacetValue `json:"sender"`
	Tag        []FacetValue `json:"tag"`
	Collection []FacetValue `json:"collection"`
	NoDate     int          `json:"no_date"`
	// AddedWeek counts the documents added in the last seven days, which the
	// filter added=7d lists.
	AddedWeek int    `json:"added_week"`
	FirstDate string `json:"first_date,omitempty"`
	LastDate  string `json:"last_date,omitempty"`
	// Attributes are the filters of the added attributes.
	Attributes []AttributeFacet `json:"attributes,omitempty"`
}

// ArrivalsResponse answers GET /api/arrivals (perm view): documents still
// processing and documents needing a look, newest first, with their true totals.
type ArrivalsResponse struct {
	Processing []DocumentRow `json:"processing"`
	NeedsLook  []DocumentRow `json:"needs_look"`
	// The totals count every such document, beyond the rows listed.
	ProcessingTotal int `json:"processing_total"`
	NeedsLookTotal  int `json:"needs_look_total"`
	// NeedsLookCauses counts those by DocumentRow's cause.
	NeedsLookCauses map[string]int `json:"needs_look_causes,omitempty"`
	// ActivityCount is the Activity badge: documents needing a look, for those
	// who may edit, plus held mail for those who see it, plus the rules needing a
	// person, for those who may change them.
	ActivityCount int `json:"activity_count"`
	// Newest are up to five ready documents, the latest added first, by which
	// one that was filed between two asks is seen.
	Newest []DocumentRow `json:"newest"`
}

// UploadResult is the outcome for one uploaded file: DocumentID when it was
// stored (or is the document it duplicates, with Duplicate set), Error when
// it was refused. Dropped says the file is a scan that was not kept, and
// DocumentID the one kept instead.
type UploadResult struct {
	Name       string `json:"name"`
	DocumentID int64  `json:"document_id,omitempty"`
	Duplicate  bool   `json:"duplicate,omitempty"`
	Dropped    bool   `json:"dropped,omitempty"`
	Error      string `json:"error,omitempty"`
}

// UploadResponse answers POST /api/documents (perm upload), a multipart form
// with one or more "files" parts. A refused file does not stop the others.
type UploadResponse struct {
	Results []UploadResult `json:"results"`
}

// ValuesResponse answers GET /api/values/{kind}?q (perm view), kind being
// sender, type, tag, person, collection or an attribute's key: the values the caller can see
// whose name contains q, with counts of visible documents. of, a sender's name, keeps only
// the accounts from that sender.
type ValuesResponse struct {
	Kind   string  `json:"kind"`
	Values []Value `json:"values"`
}
