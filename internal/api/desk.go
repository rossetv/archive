package api

// Coming is a date ahead that a document holds. Key and Name are the
// attribute's; Title is the document's with its date taken out.
type Coming struct {
	Document DocumentRow `json:"document"`
	Key      string      `json:"key"`
	Name     string      `json:"name"`
	Date     string      `json:"date"`
	Title    string      `json:"title"`
}

// DeskFolder is a collection on the desk. Papers are the ids of its newest
// documents that have a picture, at most three.
type DeskFolder struct {
	ID     int64   `json:"id"`
	Name   string  `json:"name"`
	Count  int     `json:"count"`
	Papers []int64 `json:"papers"`
}

// DeskPerson is a person on the desk with how many documents are about them.
type DeskPerson struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// DeskResponse answers GET /api/desk?today=YYYY-MM-DD (perm view), today being
// the reader's day; missing or bad is a 400. Everything is of the documents the
// caller may see.
type DeskResponse struct {
	Total     int `json:"total"`
	AddedWeek int `json:"added_week"`
	// Newest are up to five ready documents, the latest added first.
	Newest []DocumentRow `json:"newest"`
	// Coming are the soonest fifty dates from today on, of ComingTotal.
	Coming      []Coming `json:"coming"`
	ComingTotal int      `json:"coming_total"`
	// Folders are the caller's collections, the default one first, then the
	// fullest; People go by their count.
	Folders []DeskFolder `json:"folders"`
	People  []DeskPerson `json:"people"`
}

// Pile is three or more documents of one sender and type with titles alike but
// for their date. Key is what the pile filter takes; Name is the newest paper's
// title without its date, Latest that paper's date, and Count and Papers (the
// newest three with a picture) are of the documents that match the filters.
type Pile struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Sender Ref     `json:"sender"`
	Type   Ref     `json:"type"`
	Count  int     `json:"count"`
	Latest string  `json:"latest"`
	Papers []int64 `json:"papers"`
}

// PilesResponse answers GET /api/piles (perm view), which takes the document
// list's filters: the piles with a matching document, the one with the newest
// first; up to eight rows of the newest matches that are in no pile or are the
// only match of theirs; and how many loose=1 would list. With of=<document id>
// it answers that document's pile over all the caller may see, or none.
type PilesResponse struct {
	Piles   []Pile        `json:"piles"`
	OneOffs []DocumentRow `json:"one_offs"`
	Loose   int           `json:"loose"`
}
