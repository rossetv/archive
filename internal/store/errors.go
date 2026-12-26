// Package store holds the scoped reads and writes of documents: every
// exported function takes the acting principal first and sees only what the
// principal may see.
package store

import "errors"

// ErrNotFound is returned when a record does not exist or is out of the
// principal's scope; the two are indistinguishable on purpose.
var ErrNotFound = errors.New("not found")

// ErrForbidden is returned by listings when the principal lacks the permission
// the listing needs; single-document reads answer ErrNotFound instead.
var ErrForbidden = errors.New("forbidden")

// ErrChanged means the document no longer holds what the person was shown.
var ErrChanged = errors.New("this document was changed meanwhile")

// ErrInvalid wraps a request the caller got wrong, such as a bad sort or cursor.
var ErrInvalid = errors.New("invalid request")

// ErrCurrencies refuses one amount without a currency for documents whose
// amounts use different ones, which it would change.
var ErrCurrencies = invalid("These documents use different currencies. Add one, like £42.50.")
