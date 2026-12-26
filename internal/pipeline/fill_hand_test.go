package pipeline

import (
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/classify"
)

func TestAValueSetByHandWhileAFillWaitedForTheModelIsKept(t *testing.T) {
	t.Parallel()
	for key, mark := range map[string]string{
		"expires": `INSERT INTO document_by_hand (document_id, attribute_id)
			SELECT d.id, a.id FROM documents d, attributes a WHERE a.key = 'expires'`,
		"sender": fmt.Sprintf(`UPDATE documents SET set_by_person = %d`, classify.FieldSender),
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key = 'sender'`)
			id := e.file(t, "Passport of Alex")
			e.on(t, "expires")
			e.fake.set("expires", "2031-05-05")
			e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'sender'`)
			e.queueFill(t, key)
			e.jobsIdle(t)
			calls := e.asked()
			e.fake.mu.Lock()
			e.fake.duringClassify = func() { e.exec(t, mark) }
			e.fake.mu.Unlock()
			e.fillAll(t)
			if e.asked() != calls+1 {
				t.Fatalf("%d calls, want the model asked once", e.asked()-calls)
			}
			got := e.str(t, `SELECT COALESCE((SELECT text FROM document_details WHERE document_id = d.id),
				(SELECT name FROM senders WHERE id = d.sender_id), '') FROM documents d WHERE id = ?`, id)
			if got != "" {
				t.Errorf("%s = %q, want it as the person left it", key, got)
			}
		})
	}
}
