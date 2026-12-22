package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestADocumentListsItsTagsIgnoringAccents(t *testing.T) {
	s := newStore(t)
	for _, q := range []string{
		`INSERT INTO tags (id, name) VALUES (22, 'Éire'), (23, 'zoo')`,
		`INSERT INTO document_tags VALUES (3, 22), (3, 23), (3, 20)`,
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(context.Background(), alex, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tags) != 3 || got.Tags[0].Name != "Éire" || got.Tags[1].Name != "house" {
		t.Errorf("tags = %+v", got.Tags)
	}
}

func TestAnEditRecordsAndIndexesTagsIgnoringAccents(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.Edit(ctx, alex, 3, api.PatchRequest{AddTags: []api.SetRef{{Name: "zoo"}, {Name: "Éire"}, {Name: "house"}}}); err != nil {
		t.Fatal(err)
	}
	var logged, indexed string
	if err := s.db.R.QueryRow(`SELECT (SELECT group_concat(json_extract(value, '$.name'), ' ' ORDER BY key) FROM json_each(h.new)),
		(SELECT tags FROM fts WHERE rowid = 300000) FROM history h WHERE h.document_id = 3 AND h.field = 'tags'`).Scan(&logged, &indexed); err != nil {
		t.Fatal(err)
	}
	if logged != "Éire house zoo" || indexed != logged {
		t.Errorf("history has %q, the search row %q", logged, indexed)
	}
}
