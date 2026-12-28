package mail

import (
	"context"
	"testing"
	"time"
)

func TestMailThatFindsTheDiskFullIsFiledOnceThereIsRoom(t *testing.T) {
	for name, raw := range map[string][]byte{
		"from a known sender": msg("alex@example.org", acceptAddr, "a@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}),
		"from a stranger":     msg("who@example.net", acceptAddr, "b@example.net", goodAuth, att{name: "b.pdf", mime: "application/pdf", body: pdf("b")}),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.svc.Files.FreeSpace = func(string) (uint64, error) { return 0, nil }
			e.deliver(raw)
			_ = e.svc.Poll(context.Background())
			if e.count("INBOX") != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'pending' AND attempts = 1 AND outcome = ''`) != 1 {
				t.Fatal("the message was not left to be tried again")
			}
			now := e.svc.Now()
			e.svc.Now = func() time.Time { return now.Add(time.Hour) }
			e.svc.Files.FreeSpace = func(string) (uint64, error) { return 1 << 40, nil }
			e.poll()
			if e.count("INBOX") != 0 {
				t.Fatal("the message was not taken in once there was room")
			}
		})
	}
}
