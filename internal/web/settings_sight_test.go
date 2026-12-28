package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestAHiddenCollectionIsRefusedAsOneThatDoesNotExist(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	path := "/api/attributes/" + key
	e.ok(t, 200, "PATCH", path, fmt.Sprintf(`{"everywhere":false,"collections":[%d,%d]}`, e.AlexCol, e.SamCol))
	other := e.add(t, "Size", "text")
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	// Whether the attribute holds the hidden one already or not, and whatever else is wrong.
	for _, path := range []string{path, "/api/attributes/" + other} {
		for _, body := range []string{`{"everywhere":false,"collections":[%d]}`, `{"name":"","collections":[%d]}`} {
			hidden := e.call(e.Alex, "PATCH", path, strings.NewReader(fmt.Sprintf(body, e.SamCol)))
			none := e.call(e.Alex, "PATCH", path, strings.NewReader(fmt.Sprintf(body, 999)))
			if hidden.Code != http.StatusBadRequest || hidden.Code != none.Code || hidden.Body.String() != none.Body.String() {
				t.Errorf("%s %s: hidden %d %s, none %d %s", path, body, hidden.Code, hidden.Body, none.Code, none.Body)
			}
		}
	}
	got := e.ok(t, 200, "PATCH", path, fmt.Sprintf(`{"collections":[%d]}`, e.AlexCol))
	if !strings.Contains(got, `"other_collections":1`) {
		t.Errorf("the hidden collection was not kept: %s", got)
	}
}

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
	for name, req := range map[string]struct {
		method, path, body string
		code               int
	}{
		"delete an empty collection": {"PUT", "/api/collections", `{"collections":[` + both + `],"default_id":` + alex + `}`, 403},
		"move the default":           {"PUT", "/api/collections", `{"collections":[` + both + `],"default_id":` + sam + `}`, 403},
		"change the rules":           {"PUT", "/api/collection-rules", `{"rules":[]}`, 403},
		"merge tags":                 {"POST", tag + "/merge", `{"into_id":` + itoa(b) + `}`, 409},
		"delete a tag":               {"DELETE", tag, "", 409},
	} {
		rec := e.do(e.f.Alex, req.method, req.path, req.body)
		if rec.Code != req.code || !strings.Contains(rec.Body.String(), "every collection") || strings.ContainsAny(rec.Body.String()[len(`{"error":`):], "0123456789") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	e.seeAll(t)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[]}`)
	e.ok(t, 204, "DELETE", tag, "")
}

func TestASettingsManagerWithoutViewGetsCollectionsButNoCountsOrTitles(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	var tag int64
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if tag, err = taxonomy.Upsert(ctx, tx, "tag", "Energy"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, e.f.AlexDoc, tag); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE groups SET perms = perms & ~?, all_collections = 1 WHERE name = 'Alex group'`, int(authz.View))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var got api.CollectionsResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/collections", "")), &got); err != nil || len(got.Collections) < 2 {
		t.Fatalf("collections: %+v %v", got, err)
	}
	for _, c := range got.Collections {
		if c.Documents != 0 {
			t.Errorf("%s: a count of %d", c.Name, c.Documents)
		}
	}
	var tags api.TaxonomyResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/taxonomy/tag", "")), &tags); err != nil || len(tags.Values) != 0 {
		t.Errorf("tags: %+v %v", tags, err)
	}
	for _, req := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/api/taxonomy/tag/" + itoa(tag) + "/impact", "", 409},
		{"PUT", "/api/collection-rules", `{"rules":[]}`, 403},
	} {
		if rec := e.do(e.f.Alex, req.method, req.path, req.body); rec.Code != req.code || strings.Contains(rec.Body.String(), alexTitle) {
			t.Errorf("%s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE groups SET perms = 0 WHERE name = 'Alex group'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(e.f.Alex, "GET", "/api/collections", ""); rec.Code != 403 {
		t.Errorf("without View or manage_settings: %d %s", rec.Code, rec.Body)
	}
}

func TestTheAttributesCardCountsThoseOnAndCarriesTheirFault(t *testing.T) {
	e := newSettingsEnv(t)
	card := func() api.HealthPart {
		var got api.HealthResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &got); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(got.Parts, func(p api.HealthPart) bool { return p.Key == "attributes" })
		if i < 0 {
			t.Fatalf("no attributes card: %+v", got.Parts)
		}
		return got.Parts[i]
	}
	if c := card(); c.Summary != "5 of up to 12 on" || c.Link != "#/settings/attributes" {
		t.Errorf("card %+v", c)
	}
	e.health.SetFailed(health.Attributes, "", "OpenAI refused your attributes", "")
	if c := card(); c.State != "bad" || c.Summary != "OpenAI refused your attributes" {
		t.Errorf("refused: %+v", c)
	}
}
