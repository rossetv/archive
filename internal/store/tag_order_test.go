package store

import (
	"context"
	"testing"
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
