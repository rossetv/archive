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

func TestAnotherNameLeadsAPersonOnlyToAValueTheyMayPick(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	alias := func(key, name string, value int64) {
		t.Helper()
		run(t, s, "INSERT INTO attribute_aliases (attribute_id, name, value_id, batch) VALUES (?, ?, ?, '')", attributeID(t, s, key), name, value)
	}
	// Sender 11, tag 22 and the club are on documents alex cannot see.
	run(t, s, "INSERT INTO tags (id, name) VALUES (22, 'Umbrella')")
	run(t, s, "INSERT INTO document_tags VALUES (6, 22)")
	file(t, s, 6, set("a100", api.AttributeChange{Add: names("Robin's choir")}))
	alias("sender", "Clinic", 11)
	alias("sender", "Power people", 10)
	alias("tag", "Whisper", 22)
	alias("a100", "Singers", one[int64](t, s, "SELECT id FROM attribute_values WHERE name = 'Robin''s choir'"))
	got := func(doc int64) string {
		t.Helper()
		d, err := s.Get(ctx, filer, doc)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		if d.Sender != nil {
			out = append(out, d.Sender.Name)
		}
		for _, v := range d.Tags {
			out = append(out, v.Name)
		}
		v, _ := value(t, s, doc, "a100")
		return strings.Join(out, ", ") + " " + v
	}

	// On the hidden document itself, so that alex still cannot see the sender.
	file(t, s, 6, api.PatchRequest{Sender: &api.SetRef{Name: "clinic"}})
	if d := got(6); !strings.Contains(d, "Sam Only Ltd") {
		t.Errorf("for one who may pick it, another name gave %q", d)
	}

	if _, err := s.Edit(ctx, alex, 3, api.PatchRequest{Sender: &api.SetRef{Name: "Clinic"},
		Attributes: map[string]api.AttributeChange{"a100": {Add: names("Singers")}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{3}, Op: "add_tag", Value: &api.SetRef{Name: "Whisper"}}, 0); err != nil {
		t.Fatal(err)
	}
	d := got(3)
	for _, typed := range []string{"Clinic", "Whisper", "Singers"} {
		if !strings.Contains(d, typed) {
			t.Errorf("typed %q, the document has %s", typed, d)
		}
	}
	for _, hidden := range []string{"Sam Only", "Umbrella", "choir"} {
		if strings.Contains(d+strings.Join(historyOf(t, s, alex, 3), "\n"), hidden) {
			t.Errorf("alex is told of %q: %s", hidden, d)
		}
	}

	do(t, s, 9, api.PatchRequest{Sender: &api.SetRef{Name: "power people"}})
	if d := got(9); !strings.Contains(d, "Acme Energy") {
		t.Errorf("another name of a sender alex sees gave %q", d)
	}
}
