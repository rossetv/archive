//go:build !linux

// Package sandbox closes a process in, so that it is left with what it already
// has open.
package sandbox

import "errors"

// Available reports why Enter would do nothing here, nil if it closes in.
func Available() error { return errors.ErrUnsupported }

// Enter does nothing here.
func Enter() {}
