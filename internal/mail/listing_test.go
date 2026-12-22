package mail

import (
	"testing"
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
