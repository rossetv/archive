package taxonomy_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/taxonomy"
)

// A name kept with two spaces, which cleaning would write with one.
const spaced = "Old  Mill"

func TestUpsertOfAStoredNameAsWrittenFindsIt(t *testing.T) {
	_, d := setup(t)
	if _, err := d.W.Exec(`UPDATE senders SET name = ? WHERE id = 3`, spaced); err != nil {
		t.Fatal(err)
	}
	err := d.Write(ctx, func(tx *sql.Tx) error {
		id, err := taxonomy.Upsert(ctx, tx, taxonomy.Sender, " "+spaced+" ")
		if id != 3 {
			t.Errorf("id = %d", id)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRenamingToAStoredNameAsWrittenMergesIntoIt(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`UPDATE senders SET name = ? WHERE id = 3`, spaced); err != nil {
		t.Fatal(err)
	}
	id, merged, err := s.Rename(ctx, admin, taxonomy.Sender, 2, spaced)
	if err != nil || id != 3 || !merged {
		t.Errorf("id %d, merged %v, %v", id, merged, err)
	}
}

func TestSavingAValuesNameUnchangedLeavesItAlone(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`UPDATE senders SET name = CASE id WHEN 2 THEN ? ELSE 'Old Mill' END WHERE id IN (2, 3)`, spaced); err != nil {
		t.Fatal(err)
	}
	id, merged, err := s.Rename(ctx, admin, taxonomy.Sender, 2, spaced)
	if err != nil || id != 2 || merged {
		t.Errorf("id %d, merged %v, %v", id, merged, err)
	}
}

func TestANameCutAtASpaceIsRefused(t *testing.T) {
	s, d := setup(t)
	long := strings.Repeat("s", 200) + " more"
	if _, _, err := s.Rename(ctx, admin, taxonomy.Sender, 1, long); !errors.Is(err, taxonomy.ErrBadName) {
		t.Errorf("rename = %v", err)
	}
	_ = d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := taxonomy.Upsert(ctx, tx, taxonomy.Sender, long); !errors.Is(err, taxonomy.ErrBadName) {
			t.Errorf("upsert = %v", err)
		}
		return nil
	})
}
