package api

// HeldMail is a message from a sender not on the allow-list, waiting for an
// admin.
type HeldMail struct {
	ID         int64  `json:"id"`
	From       string `json:"from"`
	Subject    string `json:"subject"`
	Files      int    `json:"files"`
	ReceivedAt string `json:"received_at"`
	// Reason is why it is held: "unknown", "auth", "no_upload", "failed",
	// "no_document", "in_part", "virus" or "virus_unsure"; absent for mail held
	// before reasons were kept.
	Reason string `json:"reason,omitempty"`
	// CanAllow is false when the sender cannot go on the allow-list.
	CanAllow bool `json:"can_allow"`
	// Filed counts the documents it gave that are still in the archive, though it is still held.
	Filed int `json:"filed,omitempty"`
}

// HeldTextResponse answers GET /api/held/{id}/text (perm manage_settings): the
// words of a held message as plain text, from a stranger. Cut is set when not
// all of them are given.
type HeldTextResponse struct {
	Text string `json:"text"`
	Cut  bool   `json:"cut,omitempty"`
}

// HeldFilesResponse answers GET /api/held/{id}/files (perm manage_settings).
// GET /api/held/{id}/files/{n}/preview, n counting from 0, answers the first
// page of that file as image/jpeg.
type HeldFilesResponse struct {
	Files []HeldFile `json:"files"`
}

// HeldFile is one attachment of a held message.
type HeldFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// DropHeldResponse answers POST /api/held/{id}/drop: POST
// /api/held/{id}/undrop (204) brings the message back.
type DropHeldResponse struct {
	Undo bool `json:"undo"`
}

// ActivityResponse answers GET /api/activity (perm view). Held is filled for
// callers with manage_settings only; Warnings as in MeResponse. RulesNeed is
// filled for callers with manage_settings, collection rules only for those of
// them who see every collection: clashes first, then filing, collection and
// attribute rules that can't work, each by place. Came and Changed are read
// apart from Lately, so that neither papers nor changes push the other out.
type ActivityResponse struct {
	Processing []DocumentRow `json:"processing"`
	NeedsLook  []DocumentRow `json:"needs_look"`
	// The totals count every such document, beyond the rows listed.
	ProcessingTotal int `json:"processing_total"`
	NeedsLookTotal  int `json:"needs_look_total"`
	// NeedsLookCauses counts those by DocumentRow's cause.
	NeedsLookCauses map[string]int `json:"needs_look_causes,omitempty"`
	// RetryIDs are those Retry all reads again, listed or not, as many as one bulk change takes.
	RetryIDs  []int64      `json:"retry_ids,omitempty"`
	Held      []HeldMail   `json:"held"`
	Warnings  []HealthPart `json:"warnings"`
	RulesNeed []RuleNeed   `json:"rules_need"`
	Lately    Lately       `json:"lately"`
	// Came are the newest ready documents.
	Came []DocumentRow `json:"came"`
	// Changed are four lines of changes, those that matter first.
	Changed []ChangeLine `json:"changed"`
	// New is set only for an admin who sees every collection, and only while the archive
	// holds no document, change or held mail.
	New bool `json:"new"`
}

// ChangeLine is one change, or a run of them: at most a day of them. ID is its
// newest change and First its oldest; together they are its address at GET
// /api/changes/{id}/{first}. What says what the whole line did, Tally what it
// leaves unsaid. Changes counts what it holds and TakenBack those of them undone.
// Undone is set once all that could be undone is. See says the address has more
// to show than What. Undo is the address that takes a line of one change back,
// empty where it can't be undone now; a line of several is undone from its sheet,
// so has none here. Maker is the id of the user who made it,
// left out where their name is: two may share a name. Who is "Archive", with no
// Maker, for a choice it made between two scans. Documents counts the
// papers the reader is told of, Trash is set for a move to the Trash, and
// Replaced means later changes stand over all of it.
type ChangeLine struct {
	ID        string `json:"id"`
	First     string `json:"first"`
	At        string `json:"at"`
	From      string `json:"from"`
	What      string `json:"what"`
	Tally     string `json:"tally"`
	Who       string `json:"who,omitempty"`
	Maker     int64  `json:"maker,omitempty"`
	Claude    bool   `json:"claude"`
	Trash     bool   `json:"trash"`
	Documents int    `json:"documents"`
	Replaced  bool   `json:"replaced,omitempty"`
	// Run is the reprocessing the line is about, one of those of its press.
	Run int64 `json:"run,omitempty"`
	// Again are the runs of the press that can be taken up.
	Again     []RunAgain `json:"again,omitempty"`
	Changes   int        `json:"changes"`
	TakenBack int        `json:"taken_back"`
	Undone    bool       `json:"undone"`
	See       bool       `json:"see"`
	Undo      string     `json:"undo"`
	// Scan is the paper Archive kept, on a line of one choice between two scans.
	Scan int64 `json:"scan,omitempty"`
}

// Lately is what happened, newest first: the newest ?count= documents and
// changes (30 by default), of both kinds or, with ?show=documents or
// ?show=changes, of one. With ?from=, the time of the oldest entry shown, every
// one since then is given however many have arrived. A line of changes is
// one of them, placed by its newest change. More means there are older ones;
// Changes that the reader may see changes at all.
type Lately struct {
	Entries []LatelyEntry `json:"entries"`
	More    bool          `json:"more"`
	Changes bool          `json:"changes"`
}

// LatelyEntry is a document, placed by when it was added, or a line of changes.
type LatelyEntry struct {
	At       string       `json:"at"`
	Document *DocumentRow `json:"document,omitempty"`
	Line     *ChangeLine  `json:"line,omitempty"`
}

// RuleNeed is a rule, or two that clash, waiting for a person. List is
// "filing", "collection" or "attribute". Two Numbers, ascending, are a clash,
// and ID is its RulePair's. One number is a rule that can't work: ID is the
// rule's in filing and empty in collection. An attribute's rule has no number,
// ID is its key and Name its name.
type RuleNeed struct {
	List    string `json:"list"`
	ID      string `json:"id"`
	Numbers []int  `json:"numbers"`
	Name    string `json:"name"`
	// Reason is the AI's.
	Reason string `json:"reason"`
}

// RunAgain is a run that can be carried on, or whose unanswered documents can
// be tried again: Do is "carry_on" or "retry", and Rest, Known and Name are
// those of the Run.
type RunAgain struct {
	ID    int64  `json:"id"`
	Do    string `json:"do"`
	Name  string `json:"name"`
	Rest  string `json:"rest"`
	Known bool   `json:"known"`
}

// UndoRequest is the body of POST /api/changes/{batch}/undo (perm
// manage_settings), of the same address with ?all (perm view), which takes back
// every save of a thing of a line, and of POST
// /api/changes/{id}/{first}/undo (perm view), which takes back a whole line.
// Confirm accepts what the undo takes with it. Can, for a line, is how many of
// its things the reader was told can be undone: another number now is a 409 and
// nothing is written. Both answer with a message.
type UndoRequest struct {
	Can     int  `json:"can,omitempty"`
	Confirm bool `json:"confirm,omitempty"`
}

// UndoRefusal is the 409 body when a confirmation is needed: of the undo of an
// attribute that was added and has since got values, and of DELETE
// /api/attributes/{key}.
type UndoRefusal struct {
	Error  string          `json:"error"`
	Impact AttributeImpact `json:"impact"`
}

// AcceptHeldRequest is the body of POST /api/held/{id}/accept (perm
// manage_settings): file the held mail as that user. It answers
// AcceptHeldResponse. POST /api/held/{id}/drop (perm manage_settings) discards
// it.
type AcceptHeldRequest struct {
	UserID int64 `json:"user_id"`
}

// AcceptHeldResponse says how many documents the message gave, and whether it
// stays held, as one does that gave none or was not filed whole.
type AcceptHeldResponse struct {
	DocumentsFiled int  `json:"documents_filed"`
	Kept           bool `json:"kept,omitempty"`
}

// AllowHeldRequest is the body of POST /api/held/{id}/allow (perm
// manage_settings): file the held mail as that user and add its sender to the
// allow-list for that user. It answers AllowHeldResponse.
type AllowHeldRequest struct {
	UserID int64 `json:"user_id"`
}

// AllowHeldResponse says how much held mail from the sender was filed, the
// chosen message included, and how much stays held: unverified because the
// sender check did not vouch for it, kept because nothing
// could be filed, or not all of it.
type AllowHeldResponse struct {
	MailsFiled     int `json:"mails_filed,omitempty"`
	DocumentsFiled int `json:"documents_filed,omitempty"`
	HeldUnverified int `json:"held_unverified,omitempty"`
	HeldKept       int `json:"held_kept,omitempty"`
}
