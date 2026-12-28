//go:build linux && !amd64 && !arm64

package sandbox

import "errors"

// No filter is written for this architecture.
func filterAvailable() error { return errors.ErrUnsupported }

func enterFilter() error { return errors.ErrUnsupported }
