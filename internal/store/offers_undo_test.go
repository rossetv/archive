package store

import (
	"context"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/authz"
)

// Document 8 is in the Trash, document 1 is not.
func TestUndoIsOfferedOnlyForWhatTheReaderMayStillUndo(t *testing.T) {
	s := newStore(t)
	exec(t, s, `INSERT INTO history (id, document_id, at, user_id, field, old, new, undone_at) VALUES
		(100, 8, 500, 1, 'title', '"a"', '"b"', NULL),
		(101, 1, 500, 1, 'title', '"a"', '"b"', NULL),
		(102, 8, 1000, 1, 'trash', NULL, '"trashed"', NULL),
		(103, 1, 600, 1, 'note', '"a"', '"b"', 700)`)
	viewer := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View}
	editorOnly := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit}
	for name, c := range map[string]struct {
		p       authz.Principal
		entries []int64
		want    bool
	}{
		"an edit":                          {boss, []int64{101}, true},
		"an edit of a trashed document":    {boss, []int64{100}, false},
		"one of several":                   {boss, []int64{100, 103, 999, 101}, true},
		"already undone":                   {boss, []int64{103}, false},
		"without the right to edit":        {viewer, []int64{101}, false},
		"a trashing":                       {boss, []int64{102}, true},
		"a trashing without that right":    {editorOnly, []int64{102}, false},
		"nothing left of the whole change": {boss, nil, false},
	} {
		if got, err := s.OffersUndo(context.Background(), c.p, c.entries); err != nil || got != c.want {
			t.Errorf("%s: %v %v, want %v", name, got, err, c.want)
		}
	}
}

// A value taken off in Settings has lost its id, and its name typed again is the
// one the undo gives.
func TestTheListAfterUndoNamesAValueTypedAgainOnce(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	exec(t, s, `INSERT INTO people (id, name) VALUES (2, 'Sam Example'), (3, 'alex example')`)
	exec(t, s, `INSERT INTO document_people VALUES (1, 2), (1, 3)`)
	exec(t, s, `INSERT INTO history (id, document_id, at, user_id, via_claude, field, old, new) VALUES (50, 1, 2, NULL, 0, 'person',
		'[{"id":1,"name":"Alex Example","by_list":true},{"id":2,"name":"Sam Example"}]', '[{"id":2,"name":"Sam Example"}]')`)
	got, err := s.ListAfterUndo(ctx, boss, 50)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"alex example", "Sam Example"}; !slices.Equal(refNames(got), want) {
		t.Errorf("listed %q, want %q", refNames(got), want)
	}
}
