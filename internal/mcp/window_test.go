package mcp

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// clock lets a test move the server's time forward.
func (f *fixture) clock() (advance func(time.Duration)) {
	var offset atomic.Int64
	f.Deps.Now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	return func(d time.Duration) { offset.Add(int64(d)) }
}

func TestMovesIntoWhatOthersReadAreCountedForADayOnly(t *testing.T) {
	f := newFixture(t)
	advance := f.clock()
	home := f.shared(t)
	ids := f.docs(t, 11, f.AlexCol)
	cs := dial(t, f.serve(t), "alex-token", nil)
	move := func(ids []int64) (string, bool) {
		return call(t, cs, "bulk_edit", m{"ids": ids, "op": "set_collection", "value": m{"id": home}})
	}
	move(ids[:10])
	advance(23 * time.Hour)
	if text, isErr := move(ids[10:]); !isErr || !strings.Contains(text, "in Archive now") || !strings.Contains(text, "tomorrow") {
		t.Fatalf("within the day: %v %s", isErr, text)
	}
	advance(2 * time.Hour)
	if text, isErr := move(ids[10:]); isErr {
		t.Errorf("a day on: %s", text)
	}
}

func TestTrashingADayAgoIsNotAskedAbout(t *testing.T) {
	f := newFixture(t)
	advance := f.clock()
	ids := f.docs(t, 11, f.AlexCol)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "bulk_edit", m{"ids": ids[:10], "op": "trash"})
	advance(25 * time.Hour)
	call(t, cs, "move_to_trash", m{"id": ids[10]})
	if len(who.asked) != 0 {
		t.Errorf("asked %q", who.asked)
	}
}

func TestNothingIsKeptOfAPersonWithNothingCountedInTheLastDay(t *testing.T) {
	f := newFixture(t)
	advance := f.clock()
	g := newGuard()
	count := func(user int64, mv moves) {
		p := f.Alex
		p.UserID = user
		_, done, err := (&tools{Deps: f.Deps, p: p, g: g}).mayMove(context.Background(), "move_to_trash", nil, mv)
		if err != nil {
			t.Fatal(err)
		}
		done()
	}
	count(f.Alex.UserID, moves{})
	if len(g.since) != 0 {
		t.Fatalf("kept for nothing: %v", g.since)
	}
	count(f.Alex.UserID, moves{trash: []int64{f.AlexDoc}})
	advance(25 * time.Hour)
	count(f.Sam.UserID, moves{})
	if len(g.since) != 0 {
		t.Errorf("kept a day on: %v", g.since)
	}
}
