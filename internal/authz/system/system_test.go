package system

import (
	"testing"

	"github.com/rossetv/archive/internal/authz"
)

func TestSystemHoldsEveryPermission(t *testing.T) {
	p := Principal()
	if !p.Has(authz.ManageUsers|authz.EmptyTrash) || !p.Admin() {
		t.Fatal("system principal lacks permissions")
	}
}
