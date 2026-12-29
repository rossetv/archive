package api

// BulkRequest is the body of POST /api/bulk (web cap 500 ids). Op is one of
// add_tag, remove_tag, add_people, remove_people, set_type, set_sender (Value),
// set_collection (Value.ID), rerun (What "text" or "classify"), trash,
// set_value, add_value, remove_value (Value, on the attribute whose key is
// Attribute; set_value of an account, date, amount or text takes Change instead,
// as PatchRequest does). With Keep, a document already on the account of Change
// keeps the ID it shows: the account was picked, the ID not typed. Needs the
// perm of the operation (edit, or trash); ids
// outside the caller's scope are skipped and not counted.
type BulkRequest struct {
	IDs       []int64          `json:"ids"`
	Op        string           `json:"op"`
	Value     *SetRef          `json:"value,omitempty"`
	Change    *AttributeChange `json:"change,omitempty"`
	What      string           `json:"what,omitempty"`
	Attribute string           `json:"attribute,omitempty"`
	Keep      bool             `json:"keep,omitempty"`
}

// BulkResponse answers POST /api/bulk and POST /api/bulk/{batch}/undo (perm
// edit or trash, as the batch). Count is how many documents changed or were
// restored; Batch is the id to undo with. Undoable is false when the call
// cannot be undone (a rerun); it is left out otherwise. Skipped lists the
// documents an undo or a rerun left as they are, or that a change left because
// its attribute does not cover their collection, and only those the caller may
// hear of. A change also lists each id it found no document for, in words that do
// not say whether there is one.
type BulkResponse struct {
	Batch    string            `json:"batch"`
	Count    int               `json:"count"`
	Undoable *bool             `json:"undoable,omitempty"`
	Skipped  []SkippedDocument `json:"skipped,omitempty"`
}

// SkippedDocument is a document a batch undo or rerun left as it is, and why.
type SkippedDocument struct {
	ID  int64  `json:"id"`
	Why string `json:"why"`
}
