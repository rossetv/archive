package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestANameTypedInCapitalsIsTheSameValueWhateverItsLetters(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	name := func(n string) *api.SetRef { return &api.SetRef{Name: n} }
	bulk := func(op, value string, ids ...int64) {
		t.Helper()
		if _, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: ids, Op: op, Value: name(value)}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{Sender: name("Müller GmbH")}); err != nil {
		t.Fatal(err)
	}
	bulk("set_sender", "MÜLLER GMBH", 2, 3)
	if n := one[int](t, s, "SELECT COUNT(DISTINCT sender_id) FROM documents WHERE id IN (1,2,3)"); n != 1 {
		t.Errorf("%d senders for one name", n)
	}
	bulk("add_tag", "Ärger", 1)
	bulk("remove_tag", "ÄRGER", 1)
	if n := one[int](t, s, "SELECT COUNT(*) FROM document_tags dt JOIN tags t ON t.id = dt.tag_id WHERE t.name = 'Ärger'"); n != 0 {
		t.Error("the tag named in capitals was not taken off")
	}
}

func TestANameOverTheLimitIsRefusedWhereverItWouldBeCut(t *testing.T) {
	s := newStore(t)
	long := strings.Repeat("s", maxNameRunes) + " more"
	if _, err := s.Edit(context.Background(), alex, 1, api.PatchRequest{Sender: &api.SetRef{Name: long}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v", err)
	}
}
