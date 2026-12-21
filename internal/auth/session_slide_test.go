package auth

import (
	"testing"
	"time"

	"github.com/rossetv/archive/internal/limits"
)

func TestSessionSlidesByItsOwnLengthButNeverPastTheCurrentSetting(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	day := 24 * time.Hour

	old, _ := s.CreateSession(ctx, id, KindNormal, "", "", false) // default length
	putSignIn(t, s, 2)
	two, _ := s.CreateSession(ctx, id, KindNormal, "", "", false)
	putSignIn(t, s, 90) // lengthening later must not stretch a 2-day session
	c.add(2 * time.Minute)

	x, err := s.LookupSession(ctx, two)
	if err != nil || !x.Slid || x.ExpiresAt != c.now().Add(2*day).Unix() {
		t.Fatalf("2-day session after a minute: %+v %v, want expiry now+2d", x, err)
	}
	x, err = s.LookupSession(ctx, two)
	if err != nil || x.Slid {
		t.Fatalf("second lookup in the same minute wrote again: %+v %v", x, err)
	}

	putSignIn(t, s, 1) // shortened: the 30-day session slides by one day only
	c.add(2 * time.Minute)
	x, err = s.LookupSession(ctx, old)
	if err != nil || x.ExpiresAt != c.now().Add(day).Unix() {
		t.Fatalf("30-day session after the setting dropped to 1 day: %+v %v", x, err)
	}
	if limits.SessionTTL <= day {
		t.Fatal("test needs a default longer than a day")
	}
}
