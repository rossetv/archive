package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
)

// flat makes a text attribute that no document holds anything of.
func (f *fixture) flat(t *testing.T) attrchange.Attribute {
	t.Helper()
	a, err := f.Deps.Attributes.Add(context.Background(), byPerson(f.Alex), attrchange.New{Name: "Flat", Kind: attributes.Text, Rule: "The flat."})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *fixture) queued(t *testing.T) int {
	t.Helper()
	return f.count(t, `SELECT COUNT(*) FROM attribute_fills`)
}

func TestOlderDocumentsAreFilledInOnlyOnAYes(t *testing.T) {
	f := owner(t)
	f.flat(t)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	args := m{"attribute": "Flat"}
	if text, isErr := call(t, cs, "fill_attribute", args); !isErr || f.queued(t) != 0 {
		t.Fatalf("after a no: %s", text)
	}
	for _, want := range []string{"‘Flat’", "the 2 documents without it", "your AI key"} {
		if len(who.asked) != 1 || !strings.Contains(who.asked[0], want) {
			t.Fatalf("the question lacks %q: %q", want, who.asked)
		}
	}
	if strings.Contains(who.asked[0], "undo") {
		t.Errorf("promises an undo: %s", who.asked[0])
	}
	who.action = "accept"
	out := ok[filledOut](t, cs, "fill_attribute", args)
	if f.queued(t) != 2 || out.Documents != 2 || !strings.Contains(out.Message, "goes on by itself") {
		t.Fatalf("queued %d: %+v", f.queued(t), out)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM security_log WHERE kind = 'setting_changed' AND detail ->> 'action' = 'fill'
		AND detail ->> 'name' = 'Flat' AND detail ->> 'documents' = 2 AND detail ->> 'actor' = 'Claude'`); n != 1 {
		t.Errorf("logged %d times", n)
	}
}

func TestAYesToAFillIsNotGoodForMoreDocumentsOrWithoutTheRight(t *testing.T) {
	f := owner(t)
	f.flat(t)
	by := f.Deps.Verifier.(tokenVerifier).by
	cs := dial(t, f.serve(t), "alex-token", byHand())
	args := m{"attribute": "Flat"}
	state := send(t, cs, "fill_attribute", args, "", "").RequestState
	f.docs(t, 1, f.AlexCol)
	again := send(t, cs, "fill_attribute", args, state, "accept")
	if again.RequestState == "" || f.queued(t) != 0 {
		t.Fatalf("more documents than were read out: %+v", again.Content)
	}
	less := f.Alex
	less.Perms &^= authz.ManageSettings
	by["alex-token"] = less
	if res := send(t, cs, "fill_attribute", args, again.RequestState, "accept"); !res.IsError || f.queued(t) != 0 {
		t.Fatalf("without the right: %+v", res.Content)
	}
}

func TestNoFillIsOfferedWhereThereIsNoneToStart(t *testing.T) {
	f := owner(t)
	club := f.club(t, "Club", "Chess", f.AlexDoc, f.SamDoc)
	f.flat(t)
	who := &person{action: "accept"}
	srv := f.serve(t)
	cs := dial(t, srv, "alex-token", who.options())
	if out := ok[filledOut](t, cs, "fill_attribute", m{"attribute": club.Key}); !strings.Contains(out.Message, "No document is waiting") {
		t.Errorf("nothing left: %+v", out)
	}
	off := false
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), club.Key, attrchange.Patch{On: &off}); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(t, cs, "fill_attribute", m{"attribute": "Club"}); !isErr || !strings.Contains(text, "is off") {
		t.Errorf("off: %q", text)
	}
	sam := dial(t, srv, "sam-token", who.options())
	if text, isErr := call(t, sam, "fill_attribute", m{"attribute": "Flat"}); !isErr || text != "not allowed for this account" {
		t.Errorf("no right: %q", text)
	}
	if len(who.asked) != 0 || f.queued(t) != 0 {
		t.Errorf("asked %q, queued %d", who.asked, f.queued(t))
	}
}

func TestAFillTellsNothingOfDocumentsThePersonCannotSee(t *testing.T) {
	f := newFixture(t)
	a := f.flat(t)
	// The attribute applies only where Alex reads nothing.
	f.insert(t, `INSERT INTO attribute_collections (attribute_id, collection_id) VALUES (?, ?)`, a.ID, f.SamCol)
	f.insert(t, `UPDATE attributes SET everywhere = 0 WHERE id = ?`, a.ID)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	out := ok[filledOut](t, cs, "fill_attribute", m{"attribute": "Flat"})
	want := "Archive: Claude wants to fill in the attribute ‘Flat’ on older documents. You can see no document without it. " +
		"The AI goes through any in collections you can’t see, in the background and with your AI key. Nothing else on them changes."
	if len(who.asked) != 1 || who.asked[0] != want {
		t.Errorf("asked %q", who.asked)
	}
	if out.Documents != 0 || strings.ContainsAny(out.Message, "0123456789") || f.queued(t) != 1 {
		t.Errorf("queued %d: %+v", f.queued(t), out)
	}
}
