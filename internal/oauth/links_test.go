package oauth

import (
	"context"
	"testing"
	"time"
)

func (e *env) uploadLink(user int64) {
	e.t.Helper()
	if _, err := e.s.DB.W.Exec(`INSERT INTO upload_links (token_hash, user_id, expires_at, created_at)
		VALUES (randomblob(32), ?, 0, 0)`, user); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) uploadLinks(user int64) int {
	return e.count(`SELECT count(*) FROM upload_links WHERE user_id = ?`, user)
}

func TestEndingAConnectionRemovesThePersonsUploadLinks(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(e *env, client string, tk tokens, code string) error{
		"one person disconnected": func(e *env, _ string, _ tokens, _ string) error {
			cs, err := e.s.Clients(ctx)
			if err != nil {
				return err
			}
			return e.s.RevokeUserClient(ctx, cs[0].ID, e.user)
		},
		"client removed": func(e *env, _ string, _ tokens, _ string) error {
			cs, err := e.s.Clients(ctx)
			if err != nil {
				return err
			}
			return e.s.RevokeClient(ctx, cs[0].ID)
		},
		"everyone disconnected": func(e *env, _ string, _ tokens, _ string) error {
			return e.s.RevokeAll(ctx)
		},
		"code used twice": func(e *env, client string, _ tokens, code string) error {
			e.exchange(client, code, verifier)
			return nil
		},
		"rotated refresh token used again": func(e *env, client string, tk tokens, _ string) error {
			e.refresh(client, tk.Refresh)
			e.now = e.now.Add(refreshGrace + time.Second)
			e.refresh(client, tk.Refresh)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			client, _ := e.register(callback)
			code := e.code(client, challenge(verifier))
			tk, status := e.exchange(client, code, verifier)
			if status != 200 {
				t.Fatalf("exchange = %d", status)
			}
			other, err := e.s.Auth.CreateUser(ctx, "sam@example.com", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			e.uploadLink(e.user)
			e.uploadLink(other)
			if err := end(e, client, tk, code); err != nil {
				t.Fatal(err)
			}
			if n := e.uploadLinks(e.user); n != 0 {
				t.Errorf("%d links left", n)
			}
			// Sam never connected, so only the end of everyone's connections reaches Sam.
			want := 1
			if name == "everyone disconnected" {
				want = 0
			}
			if n := e.uploadLinks(other); n != want {
				t.Errorf("another person has %d links, want %d", n, want)
			}
		})
	}
}

func TestEndingALapsedConnectionKeepsTheLinksOfTheCurrentOne(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(e *env, client int64) error{
		"one person disconnected": func(e *env, client int64) error { return e.s.RevokeUserClient(ctx, client, e.user) },
		"client removed":          func(e *env, client int64) error { return e.s.RevokeClient(ctx, client) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			old, _ := e.connect()
			if _, err := e.s.DB.W.Exec(`UPDATE oauth_tokens SET expires_at = ? WHERE client_id = ?`, e.now.Unix(), old); err != nil {
				t.Fatal(err)
			}
			e.connect()
			e.uploadLink(e.user)
			if err := end(e, int64(e.count(`SELECT id FROM oauth_clients WHERE client_id = ?`, old))); err != nil {
				t.Fatal(err)
			}
			if n := e.uploadLinks(e.user); n != 1 {
				t.Errorf("%d links, want 1", n)
			}
		})
	}
}
