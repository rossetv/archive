package web

import (
	"testing"
)

// pollCounter wraps the fake mail service to count Trigger calls.
type pollCounter struct {
	*fakeMail
	n int
}

func (p *pollCounter) Trigger() { p.n++ }

func (m *fakeMail) Trigger() {}

func TestMailPollTriggersTheServiceForAdminsOnly(t *testing.T) {
	e := newSettingsEnv(t)
	pc := &pollCounter{fakeMail: e.mail}
	e.deps.Mail = pc
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	if got := e.do(e.f.Sam, "POST", "/api/settings/mail/poll", "").Code; got != 403 || pc.n != 0 {
		t.Fatalf("a person without manage_settings: status %d, triggers %d", got, pc.n)
	}
	e.ok(t, 204, "POST", "/api/settings/mail/poll", "")
	if pc.n != 1 {
		t.Errorf("triggers %d, want 1", pc.n)
	}
}
