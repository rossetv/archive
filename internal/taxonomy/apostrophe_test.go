package taxonomy_test

import (
	"database/sql"
	"testing"

	"github.com/rossetv/archive/internal/taxonomy"
)

func TestEitherApostropheFindsAStoredName(t *testing.T) {
	s, d := setup(t)
	upsert := func(name string) (id int64) {
		t.Helper()
		if err := d.Write(ctx, func(tx *sql.Tx) (err error) {
			id, err = taxonomy.Upsert(ctx, tx, taxonomy.Sender, name)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	curly := upsert("O’Brien")
	for _, typed := range []string{"O'Brien", "o‘brien", "OʼBrien"} {
		if got := upsert(typed); got != curly {
			t.Errorf("%q made a second sender", typed)
		}
	}
	if _, err := d.W.Exec(`UPDATE documents SET sender_id = ? WHERE id = 1`, curly); err != nil {
		t.Fatal(err)
	}
	vals, err := s.Values(ctx, admin, taxonomy.Sender, "o'bri", 0)
	if err != nil || len(vals) != 1 || vals[0].ID != curly {
		t.Errorf("finder: %+v %v", vals, err)
	}

	// Both spellings may already be stored: each stays itself.
	if _, err := d.W.Exec(`INSERT INTO senders (id, name) VALUES (50, 'O''Brien')`); err != nil {
		t.Fatal(err)
	}
	if upsert("O'Brien") != 50 || upsert("O’Brien") != curly {
		t.Error("an exact spelling did not win")
	}
	// Changing the capitals of one does not merge it into the other.
	if id, merged, err := s.Rename(ctx, admin, taxonomy.Sender, 50, "O'BRIEN"); err != nil || merged || id != 50 {
		t.Errorf("respelling: %d %v %v", id, merged, err)
	}
}
