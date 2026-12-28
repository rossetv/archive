package mail

import (
	"context"
	"errors"
	"testing"
)

func TestAcceptHeldForAnUnknownUserIsATypedError(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "m20@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	e.poll()
	ctx := context.Background()
	held, err := e.svc.ListHeld(ctx)
	if err != nil || len(held) != 1 {
		t.Fatalf("held = %+v, %v", held, err)
	}
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 424242); !errors.Is(err, ErrNoUser) {
		t.Fatalf("accept for an unknown user = %v, want ErrNoUser", err)
	}
	if e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("the message left the held list")
	}
}
