package api

// RuleOfferResponse answers GET /api/rule-offers?field=<detail> (perm
// manage_settings), where field is "title", "date" or an attribute's key, as in
// Doubt. Offer is null when none is ready, whatever the cause. The AI is not
// asked: that starts when somebody who may change settings opens a question.
type RuleOfferResponse struct {
	Offer *RuleOffer `json:"offer"`
}

// RuleOffer is clearer words for a rule that keeps causing questions about one
// detail. POST /api/rule-offers/{id}/use saves Words in place of Was, and
// /undo puts Was and the offer back; both answer 204, or 409 with
// "stale": true and nothing saved when the rule reads otherwise by now. /keep
// leaves the rule as it is, answering 204, and it is offered no other words
// while it reads so. All answer 404 for an offer that was kept.
type RuleOffer struct {
	ID      int64            `json:"id"`
	Subject RuleOfferSubject `json:"subject"`
	Was     string           `json:"was"`
	Words   string           `json:"words"`
	Reason  string           `json:"reason"`
	// Papers is on how many documents of the last 30 days, of those the reader
	// may see, the detail was asked about or corrected.
	Papers int `json:"papers"`
}

// RuleOfferSubject is the rule that Was is. Of Kind "attribute" it is that of
// the attribute with the Key and the Name. Of Kind "line" it is a filing
// instruction: ID as in FilingRule, Line its number from the top and Name the
// words before its colon, or empty.
type RuleOfferSubject struct {
	Kind string `json:"kind"`
	Key  string `json:"key,omitempty"`
	ID   int64  `json:"id,omitempty"`
	Line int    `json:"line,omitempty"`
	Name string `json:"name"`
}
