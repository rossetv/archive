package web

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/taxonomy"
)

// seeAll lets Alex see every collection.
func (e *settingsEnv) seeAll(t *testing.T) {
	t.Helper()
	if err := e.f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOnlySomeoneWhoSeesEveryCollectionMayDeleteMergeOrChangeRules(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	var a, b int64
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if a, err = taxonomy.Upsert(ctx, tx, "tag", "Energy"); err != nil {
			return err
		}
		b, err = taxonomy.Upsert(ctx, tx, "tag", "Utilities")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	alex, sam := itoa(e.f.AlexCol), itoa(e.f.SamCol)
	both := `{"id":` + alex + `,"name":"Alex household"},{"id":` + sam + `,"name":"Sam household"}`
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE collections SET is_default = id = ?`, e.f.AlexCol); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO collections (name) VALUES ('Empty')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tag := "/api/taxonomy/tag/" + itoa(a)
	for name, req := range map[string][3]string{
		"delete an empty collection": {"PUT", "/api/collections", `{"collections":[` + both + `],"default_id":` + alex + `}`},
		"move the default":           {"PUT", "/api/collections", `{"collections":[` + both + `],"default_id":` + sam + `}`},
		"change the rules":           {"PUT", "/api/collection-rules", `{"rules":[]}`},
		"merge tags":                 {"POST", tag + "/merge", `{"into_id":` + itoa(b) + `}`},
		"delete a tag":               {"DELETE", tag, ""},
	} {
		rec := e.do(e.f.Alex, req[0], req[1], req[2])
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), "who sees every collection") || strings.ContainsAny(rec.Body.String()[len(`{"error":`):], "0123456789") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	e.seeAll(t)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[]}`)
	e.ok(t, 204, "DELETE", tag, "")
}
