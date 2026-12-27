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
	// Pairs is set on the answer to a check in the filing list: all of that
	// list's pairs, possibly none. It is a pointer so that RuleAdvice stays
	// comparable.
	Pairs *[]RulePair `json:"pairs,omitempty"`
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
	// Pairs are all those of the filing list, and empty for collection.
	Pairs []RulePair `json:"pairs"`
}

// RuleAdviceRequest is the body of POST /api/rule-advice/check and
// POST /api/rule-advice/keep. Text is a rule stored in the list.
type RuleAdviceRequest struct {
	List string `json:"list"`
	Text string `json:"text"`
}

// RuleAdviceRefusal is the body of a check or an answer to a pair's question
// that was not made: 409 with NotReady when there is no AI to ask, 429 with
// Busy when too many are running. A rule not checked stays due.
type RuleAdviceRefusal struct {
	Error    string `json:"error"`
	NotReady bool   `json:"not_ready,omitempty"`
	Busy     bool   `json:"busy,omitempty"`
}

// RulePair is two filing rules that clash or say the same. Texts, Quotes and
// Rewrite hold one entry for each rule, in the same order. Who wins and the
// rules' numbers follow from where the rules now stand, so neither is here.
type RulePair struct {
	// ID is the two rules' ids, the smaller first, as "11-13".
	ID     string    `json:"id"`
	Texts  [2]string `json:"texts"`
	Quotes [2]string `json:"quotes"`
	// Same means near-duplicates rather than a clash.
	Same   bool   `json:"same"`
	Reason string `json:"reason"`
	// Note says what the offer leads to, or is empty.
	Note string `json:"note"`
	// Rewrite is empty for a rule that stays as it is.
	Rewrite [2]string `json:"rewrite"`
	// Merged is one rule in place of both, or empty.
	Merged string `json:"merged"`
	// Question and Answers are what now waits for an answer, or empty.
	Question string   `json:"question"`
	Answers  []string `json:"answers"`
	// Said is the last answer given, which led to the offer or to the second
	// question; empty when none was.
	Said string `json:"said"`
	// First is the first question, kept for as long as the pair so that it can
	// be answered again; absent when none was asked.
	First *RuleQuestion `json:"first,omitempty"`
	Kept  bool          `json:"kept"`
}

// RuleQuestion is a question about what a pair's rules mean, with ready answers.
type RuleQuestion struct {
	Question string   `json:"question"`
	Answers  []string `json:"answers"`
}

// RuleKeepBothRequest is the body of POST /api/rule-advice/keep-both, which
// answers the RulePair. The pair is named by the two rules' words, so that
// nobody keeps words they have not seen: 404 when they are no longer stored, or
// are no pair.
type RuleKeepBothRequest struct {
	Texts [2]string `json:"texts"`
}

// RuleAnswerRequest is the body of POST /api/rule-advice/answer, naming the
// pair as RuleKeepBothRequest does, with the same 404. Answer is to the question
// that waits, or with Again to the first one, clearing what was asked and
// answered before. Question, where given, is the one the person was shown (with
// Again, the first): where that is not it, the AI is not asked, nothing is
// stored and the Pair is answered as it stands.
type RuleAnswerRequest struct {
	Texts  [2]string `json:"texts"`
	Answer string    `json:"answer"`
	Again  bool      `json:"again"`
	// Question is optional: a page open across an update does not send it.
	Question string `json:"question,omitempty"`
}

// RuleAnswerResponse answers it with the Pair as it now stands, or with Failed,
// where Fault is "key", "billing", "unreachable" or empty.
type RuleAnswerResponse struct {
	Pair   *RulePair `json:"pair,omitempty"`
	Failed bool      `json:"failed,omitempty"`
	Fault  string    `json:"fault,omitempty"`
}
