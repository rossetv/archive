package taxonomy_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// people lists every document as "id:names".
func people(t *testing.T, d *db.DB) string {
	t.Helper()
	var s string
	if err := d.R.QueryRow(`SELECT group_concat(line, ' ') FROM (SELECT d.id || ':' ||
		COALESCE((SELECT group_concat(name, ',' ORDER BY name) FROM document_people JOIN people p ON p.id = person_id WHERE document_id = d.id), '') AS line
		FROM documents d ORDER BY d.id)`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func wantPeople(t *testing.T, d *db.DB, w string) {
	t.Helper()
	if got := people(t, d); got != w {
		t.Errorf("people:\n got %s\nwant %s", got, w)
	}
}

const named = "1:Alex,Sam 2:Sam 3:Alex,Robin 4:Robin"

// setupPeople is setup with documents that name one person or two, as named says.
func setupPeople(t *testing.T) (*taxonomy.Service, *db.DB) {
	t.Helper()
	s, d := setup(t)
	run(t, d, `INSERT INTO people (id, name) VALUES (1, 'Alex'), (2, 'Sam'), (3, 'Robin');
		INSERT INTO document_people VALUES (1, 1), (1, 2), (2, 2), (3, 1), (3, 3), (4, 3)`)
	wantPeople(t, d, named)
	return s, d
}

func TestUndoingARemovalOfPeopleGivesEachDocumentExactlyThoseItNamed(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*taxonomy.Service) error
		after  string
	}{
		"merge":  {func(s *taxonomy.Service) error { return s.Merge(ctx, admin, taxonomy.Person, 1, 2) }, "1:Sam 2:Sam 3:Robin,Sam 4:Robin"},
		"delete": {func(s *taxonomy.Service) error { return s.Delete(ctx, admin, taxonomy.Person, 1) }, "1:Sam 2:Sam 3:Robin 4:Robin"},
		"several merged": {func(s *taxonomy.Service) error {
			_, err := s.MergeAll(ctx, admin, taxonomy.Person, []int64{1, 3}, 2)
			return err
		}, "1:Sam 2:Sam 3:Sam 4:Sam"},
		"several deleted": {func(s *taxonomy.Service) error {
			_, err := s.DeleteAll(ctx, admin, taxonomy.Person, []int64{1, 2})
			return err
		}, "1: 2: 3:Robin 4:Robin"},
	} {
		for _, newestFirst := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				s, d := setupPeople(t)
				if err := c.change(s); err != nil {
					t.Fatal(err)
				}
				wantPeople(t, d, c.after)
				made, err := s.Changes(ctx, admin, false, 0)
				if err != nil {
					t.Fatal(err)
				}
				for i := range made {
					if !newestFirst {
						i = len(made) - 1 - i
					}
					undo(t, s, admin, made[i].Batch)
				}
				wantPeople(t, d, named)
			})
		}
	}
}

func TestAPersonPutBackInSettingsStaysBesideThoseChosenSince(t *testing.T) {
	s, d := setupPeople(t)
	st := store.New(d)
	batch := remove(t, s, taxonomy.Person, 1)
	doc, err := st.Edit(ctx, editor, 1, api.PatchRequest{People: &[]api.SetRef{{ID: 3}}})
	if err != nil {
		t.Fatal(err)
	}
	wantPeople(t, d, "1:Robin 2:Sam 3:Robin 4:Robin")
	counted(t, undo(t, s, trashManager, batch), 2, 0, 0)
	wantPeople(t, d, "1:Alex,Robin 2:Sam 3:Alex,Robin 4:Robin")
	if _, err := st.Undo(ctx, editor, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	wantPeople(t, d, named)
}

func TestUndoingARemovalOfAPersonChangesOnlyDocumentsInReachAndTellsOfNoOthers(t *testing.T) {
	s, d := setupPeople(t)
	// Limited to Home, Sam sees document 1 and his own 3 and 4, not 2.
	sam := authz.Principal{UserID: 2, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}
	for _, c := range []struct{ change, after, partly string }{
		{"delete", "1:Alex 2: 3:Alex,Robin 4:Robin", "1:Alex,Sam 2: 3:Alex,Robin 4:Robin"},
		{"merge", "1:Alex,Robin 2:Robin 3:Alex,Robin 4:Robin", "1:Alex,Sam 2:Robin 3:Alex,Robin 4:Robin"},
	} {
		var batch string
		if c.change == "delete" {
			batch = remove(t, s, taxonomy.Person, 2)
		} else {
			batch = merge(t, s, taxonomy.Person, 2, 3)
		}
		wantPeople(t, d, c.after)
		var hidden int64
		if err := d.R.QueryRow(`SELECT id FROM history WHERE document_id = 2 AND batch = ?`, batch).Scan(&hidden); err != nil {
			t.Fatal(err)
		}
		if _, err := store.New(d).Undo(ctx, sam, hidden); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("undoing the hidden document's entry: %v", err)
		}
		counted(t, undo(t, s, sam, batch), 1, 0, 1)
		wantPeople(t, d, c.partly)
		counted(t, undo(t, s, admin, batch), 1, 0, 0)
		wantPeople(t, d, named)
	}
}

// before067 is the file of a database last opened before a document could name
// several people, holding what the statements put there.
func before067(t *testing.T, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old.db")
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	files, err := filepath.Glob("../db/migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	all := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`}
	for _, f := range files {
		if name := filepath.Base(f); name < "067" {
			body, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, string(body), `INSERT INTO schema_migrations VALUES (`+name[:3]+`, '`+name+`', 1)`)
		}
	}
	for _, q := range append(all, statements...) {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%.80s: %v", q, err)
		}
	}
	return path
}

func TestChangesOfAPersonMadeBeforeTheUpgradeAreUndone(t *testing.T) {
	path := before067(t,
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
		`INSERT INTO people (id, name) VALUES (1, 'Alex'), (2, 'Sam'), (3, 'Robin')`,
		`WITH n(id, person) AS (VALUES (1, 1), (2, 2), (3, NULL), (4, 2), (5, NULL), (6, 2), (7, NULL), (8, 2))
			INSERT INTO documents (id, collection_id, owner_id, title, person_id, sha256, source, created_at, updated_at)
			SELECT id, 1, 1, 'Bill', person, printf('%064d', id), 'upload', 1, 1 FROM n`,
		`INSERT INTO history (id, document_id, at, user_id, field, old, new, batch) VALUES
			(1, 1, 1, 1, 'person', NULL, '{"id":1,"name":"Alex"}', NULL),
			(2, 2, 1, 1, 'person', '{"id":1,"name":"Alex"}', '{"id":2,"name":"Sam"}', NULL),
			(3, 3, 1, 1, 'person', '{"id":1,"name":"Alex"}', NULL, NULL),
			(4, 4, 1, 1, 'person', '{"id":9,"name":"Al","now":{"id":1,"name":"Alex","batch":"x"}}', '{"id":2,"name":"Sam"}', NULL),
			(5, 5, 1, 1, 'person', '{"id":8,"name":"Kim","by_list":true}', NULL, 'gone'),
			(6, 6, 1, 1, 'person', '{"id":7,"name":"Lee","by_list":true}', '{"id":2,"name":"Sam"}', 'merged'),
			(7, 7, 1, 1, 'person', '{"id":8,"name":"Kim","by_list":true}', NULL, 'gone'),
			(8, 8, 1, 1, 'person', '{"id":7,"name":"Lee","by_list":true}', '{"id":2,"name":"Sam"}', 'merged')`,
		`INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents) VALUES
			('gone', 1, 1, 0, 'person', 'delete', 8, 'Kim', NULL, NULL, 2), ('merged', 1, 1, 0, 'person', 'merge', 7, 'Lee', 2, 'Sam', 2)`)
	d, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	wantPeople(t, d, "1:Alex 2:Sam 3: 4:Sam 5: 6:Sam 7: 8:Sam")

	// Someone chosen since stays beside the person put back.
	run(t, d, `INSERT INTO document_people VALUES (5, 3)`)
	st, s := store.New(d), &taxonomy.Service{DB: d}
	for id := int64(1); id <= 6; id++ {
		if _, err := st.Undo(ctx, editor, id); err != nil {
			t.Errorf("entry %d: %v", id, err)
		}
	}
	wantPeople(t, d, "1: 2:Alex 3:Alex 4:Alex 5:Kim,Robin 6:Lee 7: 8:Sam")
	counted(t, undo(t, s, admin, "gone"), 1, 0, 0)
	counted(t, undo(t, s, admin, "merged"), 1, 0, 0)
	wantPeople(t, d, "1: 2:Alex 3:Alex 4:Alex 5:Kim,Robin 6:Lee 7:Kim 8:Lee")
}

func TestAChangeMadeBeforeTheUpgradeTakesOffAPersonRenamedSince(t *testing.T) {
	d, err := db.Open(ctx, before067(t,
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
		`INSERT INTO people (id, name) VALUES (1, 'Pat'), (2, 'Kim Smith')`,
		`INSERT INTO documents (id, collection_id, owner_id, title, person_id, sha256, source, created_at, updated_at) VALUES
			(1, 1, 1, 'Bill', 2, printf('%064d', 1), 'upload', 1, 1), (2, 1, 1, 'Bill', NULL, printf('%064d', 2), 'upload', 1, 1)`,
		`INSERT INTO history (id, document_id, at, user_id, field, old, new) VALUES
			(1, 1, 1, 1, 'person', '{"id":1,"name":"Pat"}', '{"id":2,"name":"Kim"}')`,
		`INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents) VALUES
			('renamed', 1, 1, 0, 'person', 'rename', 2, 'Kim', 2, 'Kim Smith', 1)`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	change(t, d, 2, api.PatchRequest{AddPeople: []api.SetRef{{Name: "Kim"}}})
	revert(t, d, 1)
	wantPeople(t, d, "1:Pat 2:Kim")
}
