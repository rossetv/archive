package mail

import "testing"

// oldRecord writes a record of a filed message as a version that kept no
// mailbox does.
func (e *env) oldRecord() {
	e.t.Helper()
	for _, q := range []string{
		`INSERT OR IGNORE INTO mail_seen (uidvalidity, uid, message_id, state, at) VALUES (1, 1, '', 'pending', ?)`,
		`UPDATE mail_seen SET state = 'done', outcome = 'imported 1' WHERE uidvalidity = 1 AND uid = 1 AND at = ?`,
	} {
		if _, err := e.d.W.Exec(q, e.svc.Now().Unix()); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestOldRecordsBesideClaimedOnesDoNotStopTheChecks(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	e.deliver(msg("alex@example.org", acceptAddr, "u1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	e.poll()
	e.oldRecord()
	e.deliver(msg("alex@example.org", acceptAddr, "u2@example.org", goodAuth, pdfAtt("b.pdf", "b")))
	e.claim()
	e.poll()
	if n := e.n(`SELECT count(*) FROM documents`); n != 2 || e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = ''`) != 0 {
		t.Fatalf("documents = %d", n)
	}
}

func TestAMailboxSetUpAfterStartingDoesNotInheritOldRecords(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	e.oldRecord()
	e.claim()
	// The same numbers in another mailbox, chosen before the first check.
	e.pointAt("other", serve(t, "other", nil, msg("alex@example.org", acceptAddr, "n1@example.org", goodAuth, pdfAtt("a.pdf", "a"))))
	e.poll()
	if n := e.n(`SELECT count(*) FROM documents`); n != 1 {
		t.Fatalf("documents = %d", n)
	}
}
