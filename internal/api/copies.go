package api

// CopyLook is what was seen of two scans, as it is stored and sent.
type CopyLook struct {
	Suggest string   `json:"suggest"`           // "new", "old", "both" or "" without a suggestion
	Judged  bool     `json:"judged"`            // false: the AI gave no answer, and only what Archive measures itself is set
	Better  string   `json:"better,omitempty"`  // which scan is the better picture: "new", "old", "same"
	Sharper string   `json:"sharper,omitempty"` // "new", "old", "same"
	Numbers string   `json:"numbers,omitempty"` // a digit differs: "misread" or "real"
	Other   bool     `json:"other,omitempty"`   // the AI takes them for different documents
	Certain bool     `json:"certain,omitempty"` // the AI is certain they are the very same document, what is filled in by hand included
	Whole   bool     `json:"whole,omitempty"`   // the AI was shown every page of both
	New     CopySeen `json:"new"`
	Old     CopySeen `json:"old"`
}

// CopySeen is what was seen of one of the two scans.
type CopySeen struct {
	Pages  int  `json:"pages"`
	DPI    int  `json:"dpi,omitempty"`    // 0: not a scan, or unknown
	Pixels int  `json:"pixels,omitempty"` // long side of the first page's picture; 0: unknown
	Typed  bool `json:"typed,omitempty"`  // the first page is no picture
	// Later is Pixels and Typed of each page after the first, of a scan short
	// enough to be shown whole.
	Later   []CopySheet `json:"later,omitempty"`
	Colour  *bool       `json:"colour,omitempty"` // nil: unknown
	Cut     string      `json:"cut,omitempty"`    // "last_line" or "edge"
	Signed  bool        `json:"signed,omitempty"`
	Stamped bool        `json:"stamped,omitempty"`
	Written bool        `json:"written,omitempty"`
	// Only is what the AI says this scan has and the other has not: "signature",
	// "stamp", "handwriting", "last_line". A second signature counts.
	Only  []string   `json:"only,omitempty"`
	Marks []CopyMark `json:"marks,omitempty"`
}

// CopySheet is what was measured of one page.
type CopySheet struct {
	Pixels int  `json:"pixels,omitempty"`
	Typed  bool `json:"typed,omitempty"`
}

// CopyMark is a place on a page that is on one scan only.
type CopyMark struct {
	Page int `json:"page"`
	Box  Box `json:"box"`
}

// CopyQuestion is ReviewResponse.Copy, set only for who may answer.
type CopyQuestion struct {
	ID    int64    `json:"id"`
	Title string   `json:"title"`           // the paper's: the filed one's, else the asking one's
	Twice bool     `json:"twice,omitempty"` // both were filed before the question
	New   CopyScan `json:"new"`
	Old   CopyScan `json:"old"`
	Look  CopyLook `json:"look"`
}

// CopyScan is one of the two papers of a question.
type CopyScan struct {
	ID      int64  `json:"id"`
	AddedAt string `json:"added_at"`
	Pages   int    `json:"pages"`
	Photo   bool   `json:"photo"`
	Filed   bool   `json:"filed"`
}

// SecondCopy is DocumentResponse.SecondCopy, on both papers of an open pair,
// only for who may answer.
type SecondCopy struct {
	Asks   int64 `json:"asks"` // the paper whose review holds the question
	Twice  bool  `json:"twice,omitempty"`
	Judged bool  `json:"judged,omitempty"`
}

// CopyAnswerRequest is the body of the answer to a question of which scan to
// keep. Answer is "new", "old" or "both".
type CopyAnswerRequest struct {
	Answer string `json:"answer"`
}

// CopyAnswerResponse says what the answer did.
type CopyAnswerResponse struct {
	Entry   int64  `json:"entry"`             // POST /api/history/{entry}/undo takes it back
	Kept    int64  `json:"kept"`              // the paper left, or the asking one after "both"
	Dropped int64  `json:"dropped,omitempty"` // the scan put in the Trash, if any
	GoesAt  string `json:"goes_at,omitempty"` // when the dropped scan leaves the Trash
	Left    bool   `json:"left,omitempty"`    // the dropped scan holds something a person set that the kept one does not
}
