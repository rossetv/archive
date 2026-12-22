package oauth

import (
	"context"
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/auth"
)

func TestRevokingOnePersonsConnectionLeavesTheOthers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	client, _ := e.register(callback)
	alex := e.user
	sam, err := e.s.Auth.CreateUser(ctx, "sam@example.com", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	connect := func(user int64) (tokens, string) {
		e.user = user
		tk, status := e.exchange(client, e.code(client, challenge(verifier)), verifier)
		if status != 200 {
			t.Fatalf("exchange = %d", status)
		}
		return tk, e.code(client, challenge(verifier)) // one code left unused
	}
	alexTk, alexCode := connect(alex)
	samTk, samCode := connect(sam)

	clients, err := e.s.Clients(ctx)
	if err != nil || len(clients) != 2 {
		t.Fatalf("clients = %v %v", clients, err)
	}
	row := clients[0].ID
	if err := e.s.RevokeUserClient(ctx, row, alex); err != nil {
		t.Fatal(err)
	}

	if _, err := e.s.Verify(ctx, alexTk.Access); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("alex's access token = %v", err)
	}
	if _, status := e.refresh(client, alexTk.Refresh); status != 400 {
		t.Errorf("alex's refresh = %d", status)
	}
	if _, status := e.exchange(client, alexCode, verifier); status != 400 {
		t.Errorf("alex's unused code = %d", status)
	}
	if _, err := e.s.Verify(ctx, samTk.Access); err != nil {
		t.Errorf("sam's access token = %v", err)
	}
	if _, status := e.refresh(client, samTk.Refresh); status != 200 {
		t.Errorf("sam's refresh = %d", status)
	}
	if _, status := e.exchange(client, samCode, verifier); status != 200 {
		t.Errorf("sam's unused code = %d", status)
	}
	if err := e.s.RevokeUserClient(ctx, row, alex); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("a second revoke = %v, want not found", err)
	}

	// The registration stays, so the last person to leave can connect again.
	if err := e.s.RevokeUserClient(ctx, row, sam); err != nil {
		t.Fatal(err)
	}
	connect(alex)
}
