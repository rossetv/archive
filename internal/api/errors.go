// Package api defines every JSON request and response body of the web API.
// The structs here are the single contract the handlers return and the front
// end reads; testdata holds one golden example for each.
//
// Conventions: json names are snake_case; dates are "YYYY-MM-DD"; timestamps
// are RFC3339 in UTC; taxonomy and collection references are Ref; permission
// names are those of package authz. Every error is an Error body with a
// non-2xx status: 400 bad input, 401 not signed in, 403 not allowed or step-up
// needed, 404 missing (also for anything out of the caller's scope), 409
// conflict, 429 rate limited.
package api

import "encoding/json"

// Error is the body of every non-2xx response.
type Error struct {
	Error string `json:"error"`
}

// Ref names a taxonomy value or a collection.
type Ref struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// SetRef picks a taxonomy value in a request: an existing one by ID, or one
// created (or found by name) from Name. Both empty clears the field.
type SetRef struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// Value is a taxonomy value with the number of documents that use it. Also
// holds the other names it is written as. For an account, IDs are its IDs, Of
// is the sender it is from and Own the name typed over the sender's.
type Value struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Also  []string `json:"also,omitempty"`
	IDs   []string `json:"ids,omitempty"`
	Of    string   `json:"of,omitempty"`
	Own   string   `json:"own,omitempty"`
}

// TestResult is the answer to a "test this connection" call.
type TestResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	// Refused is set by an AI key test when saving that key would be refused.
	Refused bool `json:"refused,omitempty"`
	// Restarted is set by an AI key test that lets reading resume.
	Restarted *Restarted `json:"restarted,omitempty"`
}

// Restarted says that documents the AI had stopped were started again. Documents
// is how many, left out when some of them are ones the asker may not see.
type Restarted struct {
	Documents *int `json:"documents,omitempty"`
}

// SecretStatus is all a response ever says about a saved secret.
type SecretStatus struct {
	Set          bool    `json:"set"`
	SetAt        *string `json:"set_at"` // RFC3339, null when not set
	NeedsReentry bool    `json:"needs_reentry"`
	LastStatus   string  `json:"last_status"`
}

// SecretUpdate is a secret in a request. Absent keeps the saved secret, null
// removes it, a string replaces it. Use it with the omitzero tag.
type SecretUpdate struct {
	Present bool
	Value   *string
}

// Replace builds an update that stores v.
func Replace(v string) SecretUpdate { return SecretUpdate{Present: true, Value: &v} }

// Remove builds an update that deletes the saved secret.
func Remove() SecretUpdate { return SecretUpdate{Present: true} }

// IsZero tells encoding/json to omit an absent field.
func (s SecretUpdate) IsZero() bool { return !s.Present }

// MarshalJSON writes null for a removal and the string for a replacement.
func (s SecretUpdate) MarshalJSON() ([]byte, error) {
	if s.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*s.Value)
}

// UnmarshalJSON marks the field present, so null differs from absent.
func (s *SecretUpdate) UnmarshalJSON(b []byte) error {
	s.Present = true
	s.Value = nil
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &s.Value)
}
