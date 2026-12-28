//go:build !linux

// Package sandbox closes a process in, so that it is left with what it already
// has open.
package sandbox

import "errors"

// Available reports why Enter would do nothing here, nil if it closes in.
func Available() error { return errors.ErrUnsupported }

// Status says in a sentence each which protections do not work here.
func Status() []string {
	return []string{"PDFs and photos are opened without a sandbox: it needs Linux."}
}

// Enter does nothing here.
func Enter() {}
