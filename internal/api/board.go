package api

// LetterResponse is the body of GET /api/settings/letter. Letter is the newest
// live document that came by email, has been read and may be seen by the
// caller, null where there is none. Reading is true while a newer emailed one
// the caller may see is still being processed.
type LetterResponse struct {
	Letter  *Letter `json:"letter"`
	Reading bool    `json:"reading"`
}

// Letter is an emailed document. By is the person it was filed as, When is when
// it arrived (RFC3339). Lines are at most three of its values, in the order
// account, amount, due date, note.
type Letter struct {
	ID         int64            `json:"id"`
	Title      string           `json:"title"`
	Sender     *Ref             `json:"sender,omitempty"`
	By         Ref              `json:"by"`
	When       string           `json:"when"`
	Collection Ref              `json:"collection"`
	Lines      []AttributeValue `json:"lines"`
}

// ExamplesResponse is the body of GET /api/attributes/examples: by attribute
// key, the value of the newest live, read document the caller may see that has
// one. An attribute that is off or has no such document is absent.
type ExamplesResponse struct {
	Examples map[string]AttributeValue `json:"examples"`
}
