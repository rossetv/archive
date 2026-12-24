package api

// RuleAdvice is what is known of one plain-language rule. It answers
// POST /api/rule-advice/check and POST /api/rule-advice/keep.
type RuleAdvice struct {
	Text string `json:"text"`
	// Verdict is "works", "improve", "broken", or empty when never judged.
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	// Rewrite is a rule to use instead, or empty; Note helps with it.
	Rewrite string `json:"rewrite"`
	Note    string `json:"note"`
	Kept    bool   `json:"kept"`
	// Due means the rule is to be checked without being asked for.
	Due bool `json:"due"`
	// Failed means the last check brought no verdict; an older one stays.
	Failed bool `json:"failed"`
	// Fault is set on the answer to a check that failed in a way the next one
	// would too: "key", "billing" or "unreachable".
	Fault string `json:"fault,omitempty"`
}

// RuleAdviceResponse answers GET /api/rule-advice?list=filing|collection, with
// the plain-language rules of the list in their order. Ready means rules are
// checked without being asked for. It is false when no AI is set up, and when
// the one set up is known not to work, which NotWorking tells apart. Fault then
// says why, where that is known: "key" or "billing".
type RuleAdviceResponse struct {
	Ready      bool         `json:"ready"`
	NotWorking bool         `json:"not_working"`
	Fault      string       `json:"fault,omitempty"`
	Advice     []RuleAdvice `json:"advice"`
}

// RuleAdviceRequest is the body of POST /api/rule-advice/check and
// POST /api/rule-advice/keep. Text is a rule stored in the list.
type RuleAdviceRequest struct {
	List string `json:"list"`
	Text string `json:"text"`
}

// RuleAdviceRefusal is the body of a check that was not made: 409 with NotReady
// when there is no AI to ask, 429 with Busy when too many checks are running.
// The rule stays due.
type RuleAdviceRefusal struct {
	Error    string `json:"error"`
	NotReady bool   `json:"not_ready,omitempty"`
	Busy     bool   `json:"busy,omitempty"`
}
