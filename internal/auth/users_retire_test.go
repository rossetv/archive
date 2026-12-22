package auth

import (
	"errors"
	"strings"
	"testing"
)

func giveDocument(t *testing.T, s *Service, owner int64) {
	t.Helper()
	if _, err := s.DB.W.Exec(`INSERT INTO collections (name) VALUES ('Household')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.W.Exec(`INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
		VALUES ((SELECT max(id) FROM collections), ?, 'Water bill', 'ready', 'a.pdf', 'application/pdf', ?, 'upload', 1, 1)`, owner, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
}

func TestDeletingAnOwnerOfDocumentsRetiresThemAndKeepsTheDocuments(t *testing.T) {
	s, _ := newSvc(t)
	adminSetup(t, s)
	sam, err := s.CreateUser(ctx, "sam@example.com", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	giveDocument(t, s, sam)
	tok, err := s.CreateSession(ctx, sam, KindNormal, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, sam); err != nil {
		t.Fatalf("delete an owner of documents: %v", err)
	}
	var n int
	if err := s.DB.R.QueryRow(`SELECT count(*) FROM documents WHERE owner_id = ?`, sam).Scan(&n); err != nil || n != 1 {
		t.Fatalf("documents kept: %d %v", n, err)
	}
	if _, err := s.LookupSession(ctx, tok); err == nil {
		t.Error("the removed person's session still works")
	}
	if _, err := s.PrincipalFor(ctx, sam); !errors.Is(err, ErrDisabled) {
		t.Errorf("principal of a removed person: %v, want ErrDisabled", err)
	}
	if _, err := s.CreateUser(ctx, "sam@example.com", "Sam again"); err != nil {
		t.Errorf("the address was not freed: %v", err)
	}
	if err := s.DeleteUser(ctx, sam); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing twice: %v, want ErrNotFound", err)
	}
}

func TestRetiringTheOnlyAdminWhoOwnsDocumentsIsRefused(t *testing.T) {
	s, _ := newSvc(t)
	admin := adminSetup(t, s)
	giveDocument(t, s, admin)
	if err := s.DeleteUser(ctx, admin); !errors.Is(err, ErrFullAccess) {
		t.Fatalf("got %v, want ErrFullAccess", err)
	}
	if u, err := s.GetUser(ctx, admin); err != nil || u.Disabled {
		t.Fatalf("the refusal was not rolled back: %+v %v", u, err)
	}
}
