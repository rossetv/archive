package api

// Attribute is something the household records about its documents. Builtin
// names a ready-made one, whose Key it then is, and is absent for the
// household's own, keyed "a<id>". Kind is
// "one", "several", "id", "text", "date" or "amount". Line says what it is.
// Unless Everywhere, it applies in Collections (ids) only. Ask means an unsure
// AI asks rather than leaves it empty. OnRows means its value shows on rows.
type Attribute struct {
	Key         string  `json:"key"`
	Builtin     string  `json:"builtin,omitempty"`
	Name        string  `json:"name"`
	Kind        string  `json:"kind"`
	Line        string  `json:"line"`
	Ask         bool    `json:"ask"`
	Everywhere  bool    `json:"everywhere"`
	Collections []int64 `json:"collections"`
	OnRows      bool    `json:"on_rows"`
}

// AttributeValue is what one document holds for an attribute. Which of the
// members after Kind is set follows from the kind: Refs for "one" and
// "several", Account for "id", and Text, Date (YYYY-MM-DD) or Amount.
type AttributeValue struct {
	Key     string        `json:"key"`
	Kind    string        `json:"kind"`
	Refs    []Ref         `json:"refs,omitempty"`
	Account *AccountValue `json:"account,omitempty"`
	Text    string        `json:"text,omitempty"`
	Date    string        `json:"date,omitempty"`
	Amount  *AmountValue  `json:"amount,omitempty"`
}

// AccountValue is an ID that comes back. Of is who it is with, absent where
// only the ID can be shown. ID is the one read on this document.
type AccountValue struct {
	ValueID int64  `json:"value_id"`
	Of      string `json:"of,omitempty"`
	ID      string `json:"id"`
}

// AmountValue is money: Figure is a decimal number such as "132.08", Currency
// an ISO code or "" when not known.
type AmountValue struct {
	Figure   string `json:"figure"`
	Currency string `json:"currency"`
}

// AttributeChange is a new value for one attribute in a PatchRequest; one of
// its forms is given. Ref picks the one name, Add and Remove change several
// names and Refs replaces them all. ID is one account's ID, IDs puts all of
// them on one account. Clear empties the attribute.
type AttributeChange struct {
	Ref    *SetRef      `json:"ref,omitempty"`
	Add    []SetRef     `json:"add,omitempty"`
	Remove []int64      `json:"remove,omitempty"`
	Refs   []SetRef     `json:"refs,omitzero"`
	Text   *string      `json:"text,omitempty"`
	Date   *string      `json:"date,omitempty"`
	Amount *AmountValue `json:"amount,omitempty"`
	ID     *string      `json:"id,omitempty"`
	IDs    []string     `json:"ids,omitempty"`
	Clear  bool         `json:"clear,omitempty"`
}

// PlacesResponse answers GET /api/documents/{id}/places (perm view): where on
// the pages the document's IDs are printed.
type PlacesResponse struct {
	Places []Place `json:"places"`
}

// Place is where the value of the attribute Key is printed.
type Place struct {
	Key  string `json:"key"`
	Page int    `json:"page"`
	Box  Box    `json:"box"`
}

// AttributeFacet is the filter of one attribute in FacetsResponse. A list or
// ID attribute has Values; a date or amount attribute has Any, set when some
// document has a value, and an amount the Currency most used.
type AttributeFacet struct {
	Key      string                `json:"key"`
	Values   []AttributeFacetValue `json:"values,omitzero"`
	Any      bool                  `json:"any,omitempty"`
	Currency string                `json:"currency,omitempty"`
}

// AttributeFacetValue is a FacetValue of an attribute. An account also has Of,
// its ID and all its IDs.
type AttributeFacetValue struct {
	Value string   `json:"value"`
	Name  string   `json:"name"`
	Of    string   `json:"of,omitempty"`
	ID    string   `json:"id,omitempty"`
	IDs   []string `json:"ids,omitempty"`
	Count int      `json:"count"`
}

// SettingsAttribute is an attribute as Settings shows it, on or off. Documents
// is how many carry it. Advice is absent while its rule has no verdict.
type SettingsAttribute struct {
	Attribute
	// OtherCollections is how many collections it applies in that the caller
	// cannot see; Collections leaves them out, and a PATCH keeps them.
	OtherCollections int         `json:"other_collections,omitempty"`
	Rule             string      `json:"rule"`
	On               bool        `json:"on"`
	Documents        int         `json:"documents"`
	Advice           *RuleAdvice `json:"advice,omitempty"`
	// Filling is absent unless a fill of older documents runs.
	Filling *AttributeFilling `json:"filling,omitempty"`
	// ByArchive means Archive fills it in itself, from the file and without AI.
	ByArchive bool `json:"by_archive,omitempty"`
	// Values are Origin's two, digital first.
	Values []Ref `json:"values,omitempty"`
}

// AttributeFilling is how far a fill is, over the documents the caller sees:
// Done of Total, both 0 when none of theirs is left. Resting means it waits for
// the AI provider.
type AttributeFilling struct {
	Done    int  `json:"done"`
	Total   int  `json:"total"`
	Resting bool `json:"resting,omitempty"`
}

// AttributesResponse answers GET /api/attributes (perm manage_settings, as all
// routes under it). On counts those on, of at most Most; Filed is how many
// documents there are; PutBack lists the ready-made ones that were deleted and
// can be put back.
type AttributesResponse struct {
	Attributes []SettingsAttribute `json:"attributes"`
	On         int                 `json:"on"`
	Most       int                 `json:"most"`
	Filed      int                 `json:"filed"`
	PutBack    []ReadyAttribute    `json:"put_back"`
}

// ReadyAttribute names a ready-made attribute.
type ReadyAttribute struct {
	Builtin string `json:"builtin"`
	Name    string `json:"name"`
}

// NewAttributeRequest is the body of POST /api/attributes, which answers
// SettingsAttribute. Fill asks for it to be filled in on documents already
// filed.
type NewAttributeRequest struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Rule string `json:"rule"`
	Fill bool   `json:"fill,omitempty"`
}

// AttributePatchRequest is the body of PATCH /api/attributes/{key}, which
// answers SettingsAttribute; absent fields are kept. DELETE
// /api/attributes/{key}?confirm=1 answers 204; without confirm it deletes
// nothing and answers 409 UndoRefusal. A new Rule sent with RuleWas, the rule
// it was made from, is refused 409 with "stale": true once that is another, or
// the attribute is gone.
type AttributePatchRequest struct {
	Name        *string  `json:"name,omitempty"`
	Rule        *string  `json:"rule,omitempty"`
	RuleWas     *string  `json:"rule_was,omitempty"`
	On          *bool    `json:"on,omitempty"`
	Ask         *bool    `json:"ask,omitempty"`
	Everywhere  *bool    `json:"everywhere,omitempty"`
	Collections *[]int64 `json:"collections,omitempty"`
	OnRows      *bool    `json:"on_rows,omitempty"`
}

// AttributeImpact answers GET /api/attributes/{key}/impact: what deleting the
// attribute would take. Documents, InTrash and Samples are as in
// ImpactResponse, and Values is how many names or accounts go with it.
type AttributeImpact struct {
	Documents int      `json:"documents"`
	InTrash   int      `json:"in_trash,omitempty"`
	Samples   []string `json:"samples"`
	Values    int      `json:"values"`
	// NamesAccounts is set for Sender while an account is named after its
	// sender, and would show only its ID.
	NamesAccounts bool `json:"names_accounts,omitempty"`
}

// AttributeMergeImpact answers GET /api/attributes/{key}/merge-impact?into=:
// how many documents carry the attribute, and how many of those the other too.
// NamesAccounts is as in AttributeImpact.
type AttributeMergeImpact struct {
	Documents     int  `json:"documents"`
	Both          int  `json:"both"`
	NamesAccounts bool `json:"names_accounts,omitempty"`
}

// AttributeMergeRequest is the body of POST /api/attributes/{key}/merge: the
// attribute is folded into the one whose key is Into.
type AttributeMergeRequest struct {
	Into string `json:"into"`
}

// FillResponse answers /api/attributes/{key}/fill: how many documents a fill
// would take (GET) or has queued (POST).
type FillResponse struct {
	Documents int `json:"documents"`
}

// AttributeRuleRequest is the body of POST /api/attributes/check and
// /api/attributes/keep, for an attribute stored or not. They answer
// RuleAdvice, or RuleAdviceRefusal when no check was made.
type AttributeRuleRequest struct {
	// Key is that of the attribute being edited, empty for a new one.
	Key  string `json:"key,omitempty"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Rule string `json:"rule"`
}

// PutBackRequest is the body of POST /api/attributes/put-back.
type PutBackRequest struct {
	Builtin string `json:"builtin"`
}

// AttributeSetupRequest is the body of PUT /api/attributes/setup: the
// ready-made attributes to have on, by Builtin.
type AttributeSetupRequest struct {
	On []string `json:"on"`
}
