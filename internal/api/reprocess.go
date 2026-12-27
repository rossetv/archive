package api

// ReprocessSubject is what a reprocessing is about, in one of three forms: a
// stored attribute (Key, with Way "fill" or "redo"), one not stored yet (Draft,
// for an estimate only, with Way "redo" where it is a changed rule) or
// instructions (Rules).
type ReprocessSubject struct {
	Key   string          `json:"key,omitempty"`
	Way   string          `json:"way,omitempty"`
	Draft *ReprocessDraft `json:"draft,omitempty"`
	Rules []string        `json:"rules,omitempty"`
}

// ReprocessDraft is an attribute not stored yet.
type ReprocessDraft struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Rule string `json:"rule"`
}

// EstimateRequest is the body of POST /api/reprocess/estimate (perm
// manage_settings, as all routes under /api/reprocess), which answers Estimate.
// Several subjects are one sum.
type EstimateRequest struct {
	Subjects []ReprocessSubject `json:"subjects"`
}

// Estimate is what a reprocessing would take. Documents is how many the caller
// sees, and Unseen that there may be more. Nothing means the instructions can
// change nothing on filed documents. Rate is "free", "half" or "full". Cost is
// empty where not Known or free. Within is "day", "usually_day", or empty at
// full price. Agreed is sent back to start it.
type Estimate struct {
	Documents int    `json:"documents"`
	Unseen    bool   `json:"unseen"`
	Nothing   bool   `json:"nothing"`
	Rate      string `json:"rate"`
	Cost      string `json:"cost"`
	Known     bool   `json:"known"`
	Tokens    int    `json:"tokens"`
	Within    string `json:"within"`
	NoKey     bool   `json:"no_key"`
	Agreed    string `json:"agreed"`
}

// ReprocessRequest is the body of POST /api/reprocess, which answers
// RunsResponse with one run for each subject. 409 with "already_running",
// "no_key" or "not_stored" (an instruction not in the list) is an Error;
// "estimate_changed" is an EstimateRefusal.
type ReprocessRequest struct {
	Subjects []ReprocessSubject `json:"subjects"`
	Agreed   string             `json:"agreed"`
}

// EstimateRefusal is the 409 body of a start whose agreed estimate no longer
// holds: nothing started, and Estimate is the new one.
type EstimateRefusal struct {
	Error    string   `json:"error"`
	Estimate Estimate `json:"estimate"`
}

// RunsResponse answers GET /api/reprocess, newest first, of the last 30 days,
// and POST /api/reprocess.
type RunsResponse struct {
	Runs []Run `json:"runs"`
}

// Run is one reprocessing. Way is "fill", "redo" or "origin" and State
// "running", "stopped" or "ended", with Why it is not running. Resting is what it
// waits for: "key", "billing", "down" or "other". Documents, Done, Changed, Empty (gone
// through with no value, in a fill) and Unanswered count those the caller sees,
// and Unseen says there may be more. Cost is the whole cost so far, and Rest
// about what carrying on or trying again would cost, or where no price is known
// the tokens it would still send, such as "330,000 tokens".
// Together holds the other runs of the same press, whose changes and undo are
// one. Can lists "stop", "carry_on", "retry" and "undo".
type Run struct {
	ID         int64    `json:"id"`
	Way        string   `json:"way"`
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	Rules      []string `json:"rules"`
	State      string   `json:"state"`
	Why        string   `json:"why"`
	Resting    string   `json:"resting"`
	Rate       string   `json:"rate"`
	Within     string   `json:"within"`
	Documents  int      `json:"documents"`
	Done       int      `json:"done"`
	Changed    int      `json:"changed"`
	Empty      int      `json:"empty"`
	Unanswered int      `json:"unanswered"`
	Unseen     bool     `json:"unseen"`
	Cost       string   `json:"cost"`
	Known      bool     `json:"known"`
	Rest       string   `json:"rest"`
	Together   []int64  `json:"together"`
	StartedAt  string   `json:"started_at"`
	EndedAt    string   `json:"ended_at"`
	Undone     bool     `json:"undone"`
	Can        []string `json:"can"`
}

// RestRequest is the body of POST /api/reprocess/{id}/carry-on and /retry, which
// answer the Run, as /stop does. Rest is the figure the person saw: another one
// now is refused 409 with the Run.
type RestRequest struct {
	Rest string `json:"rest"`
}

// ReprocessChanges answers GET /api/reprocess/{id}/changes?after=&limit=, what
// the runs of one press changed. Next is the after of the next page, empty at the
// end.
type ReprocessChanges struct {
	Changed   int                   `json:"changed"`
	Documents []ReprocessedDocument `json:"documents"`
	Next      string                `json:"next"`
	Unseen    bool                  `json:"unseen"`
}

// ReprocessedDocument is one document of ReprocessChanges.
type ReprocessedDocument struct {
	ID      int64               `json:"id"`
	Title   string              `json:"title"`
	Changes []ReprocessedChange `json:"changes"`
}

// ReprocessedChange is what one detail held before and after, empty for nothing.
type ReprocessedChange struct {
	Detail string `json:"detail"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// UndoRunResponse answers POST /api/reprocess/{id}/undo. Skipped names only
// documents the caller sees.
type UndoRunResponse struct {
	Count   int               `json:"count"`
	Skipped []SkippedDocument `json:"skipped"`
	Unseen  bool              `json:"unseen"`
}

// RuleRequest is the body of POST /api/rule-request (perm manage_settings): what
// the person wants, in their words, and the questions answered so far. It
// answers Suggestion, or 409 "not_ready" or 429 "busy".
type RuleRequest struct {
	Text  string           `json:"text"`
	Asked []AskedAndAnswer `json:"asked"`
}

// AskedAndAnswer is a question of a Suggestion and what the person answered.
type AskedAndAnswer struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// Suggestion is what would do what was asked: an attribute, an instruction or
// both. Cannot says what can't be done, and may come with the nearest thing. A
// Question comes alone, with Answers to pick from. A request the AI could not be
// asked has only Failed and Fault ("key", "billing" or "unreachable").
type Suggestion struct {
	Cannot      string              `json:"cannot"`
	Question    string              `json:"question"`
	Answers     []string            `json:"answers"`
	Attribute   *SuggestedAttribute `json:"attribute"`
	Instruction string              `json:"instruction"`
	Failed      bool                `json:"failed,omitempty"`
	Fault       string              `json:"fault,omitempty"`
}

// SuggestedAttribute is the attribute of a Suggestion. Do is "add", "turn_on",
// "put_back" or "change", and Was the stored rule a change replaces.
type SuggestedAttribute struct {
	Do        string `json:"do"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Rule      string `json:"rule"`
	Was       string `json:"was"`
	ByArchive bool   `json:"by_archive"`
}
