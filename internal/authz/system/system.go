// Package system gives background work a principal that sees every document.
// Importing it is restricted by the linter to the packages that run without a
// signed-in user.
package system

import "github.com/rossetv/archive/internal/authz"

// Principal returns the all-seeing principal.
func Principal() authz.Principal { return authz.MintSystem() }
