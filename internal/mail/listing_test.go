package mail

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func zipAtt(name string) att {
	return att{name: name, mime: "application/zip", body: []byte("PK\x03\x04" + name)}
}

func TestAReusedMessageIDDoesNotHideTheNextMailsNotes(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"first.zip", "second.zip"} {
		e.deliver(msg("alex@example.org", acceptAddr, "same@example.org", goodAuth, zipAtt(name)))
	}
	e.poll()
	if got := e.outcomes(); len(got) != 2 {
		t.Fatalf("notes = %q", got)
	}
}

func TestLossesStayListedAheadOfMailWithNothingAttached(t *testing.T) {
	e := newEnv(t)
	now := e.svc.Now()
	note := func(ref, outcome string, age time.Duration) {
		e.svc.noteSkippedFrom(context.Background(), ref, "alex@example.org", ref, outcome)
		if _, err := e.d.W.Exec(`UPDATE mail_skipped SET at = ? WHERE ref = ?`, now.Add(-age).Unix(), ref); err != nil {
			t.Fatal(err)
		}
	}
	note("loss", "Unsupported file type: tax-return.zip", time.Hour)
	for i := range 25 {
		note(fmt.Sprint("thanks", i), noAttachments, time.Duration(i)*time.Minute)
	}
	st, err := e.svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.RecentSkipped) != 20 || st.RecentSkipped[0].Subject != "loss" || st.SkippedMore != 6 {
		t.Fatalf("listed = %d, first = %q, more = %d", len(st.RecentSkipped), st.RecentSkipped[0].Subject, st.SkippedMore)
	}
}
