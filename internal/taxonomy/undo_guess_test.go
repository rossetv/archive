package taxonomy_test

import (
	"database/sql"
	"testing"

	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestUndoingARemovalBringsAGuessBackAsAGuess(t *testing.T) {
	deleted := func(kind string) func(*taxonomy.Service) error {
		return func(s *taxonomy.Service) error { return s.Delete(ctx, editor, kind, 1) }
	}
	merged := func(s *taxonomy.Service) error { return s.Merge(ctx, editor, taxonomy.Sender, 1, 3) }
	for name, c := range map[string]struct {
		key    string
		guess  bool
		remove func(*taxonomy.Service) error
		// What filing the paper again does to it before the undo.
		refile  string
		unsure  store.Unsure
		want    string
		guessed bool
	}{
		"not filed again": {"sender", true, deleted(taxonomy.Sender),
			"", store.Unsure{}, "Acme/bills", true},
		"sender left empty": {"sender", true, deleted(taxonomy.Sender),
			"", store.Unsure{Empty: []string{"sender"}}, "Acme/bills", true},
		"sure of another tag": {"tag", true, deleted(taxonomy.Tag),
			`INSERT INTO document_tags VALUES (1, 2)`, store.Unsure{Sure: []string{"tag"}}, "Acme/bills,tax", true},
		"sure of another sender": {"sender", true, deleted(taxonomy.Sender),
			`UPDATE documents SET sender_id = 2 WHERE id = 1`, store.Unsure{Sure: []string{"sender"}}, "Zed/bills", false},
		"merged, then sure of the other": {"sender", true, merged,
			"", store.Unsure{Sure: []string{"sender"}}, "Acme/bills", true},
		"was sure": {"sender", false, deleted(taxonomy.Sender),
			"", store.Unsure{Empty: []string{"sender"}}, "Acme/bills", false},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			file := func(u store.Unsure) {
				t.Helper()
				if err := d.Write(ctx, func(tx *sql.Tx) error { return store.SetUnsure(ctx, tx, 1, u) }); err != nil {
					t.Fatal(err)
				}
			}
			if c.guess {
				file(store.Unsure{Guessed: []string{c.key}})
			}
			if err := c.remove(s); err != nil {
				t.Fatal(err)
			}
			if c.refile != "" {
				if _, err := d.W.Exec(c.refile); err != nil {
					t.Fatal(err)
				}
			}
			file(c.unsure)
			var batch string
			if err := d.R.QueryRow(`SELECT batch FROM value_changes`).Scan(&batch); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Undo(ctx, editor, batch); err != nil {
				t.Fatal(err)
			}
			var guessed bool
			if err := d.R.QueryRow(`SELECT `+store.Guessed("1", "?1"), c.key).Scan(&guessed); err != nil {
				t.Fatal(err)
			}
			if got := values(t, d); got != c.want || guessed != c.guessed {
				t.Errorf("got %q guessed %v, want %q guessed %v", got, guessed, c.want, c.guessed)
			}
		})
	}
}
