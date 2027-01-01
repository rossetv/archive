package mail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/settings"
)

// unlock leaves a paper as unlocking its PDF does: another file, and the locked one on record.
func (e *env) unlock(name string) {
	e.t.Helper()
	for _, q := range []string{
		`INSERT INTO unlocked_papers (document_id, locked_sha, at) SELECT id, sha256, 1 FROM documents WHERE filename = ?`,
		`UPDATE documents SET sha256 = printf('%064d', id) WHERE filename = ?`,
	} {
		if _, err := e.d.W.Exec(q, name); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestAnEmailReadAgainAfterItsPaperWasUnlockedMakesNoSecondPaper(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.svc.principal(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	m, err := readEntity(msg("alex@example.org", acceptAddr, "u1@example.org", goodAuth, pdfAtt("a.pdf", "locked")))
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings.Mail{AcceptAddresses: []string{acceptAddr}}
	read := func() {
		t.Helper()
		if _, _, err := e.svc.file(ctx, p, m, cfg, proof{}, "x", nil); err != nil {
			t.Fatal(err)
		}
	}
	read()
	e.unlock("a.pdf")
	read()
	if n := e.n(`SELECT count(*) FROM documents`); n != 1 {
		t.Errorf("documents = %d", n)
	}
}

func TestHeldMailPartlyFiledIsNotFiledAgainOnceItsPaperWasUnlocked(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// Sam sees nothing of Alex's, so only the message itself can tell that a.pdf is in.
	for _, q := range []string{
		`INSERT INTO groups (id, name, perms) VALUES (2, 'Senders', ` + fmt.Sprint(int64(authz.Upload)) + `)`,
		`UPDATE group_members SET group_id = 2 WHERE user_id = 2`,
	} {
		if _, err := e.d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	held := e.holdAll(msg("robin@example.net", acceptAddr, "u2@example.net", netAuth, pdfAtt("a.pdf", "locked"), pdfAtt("b.pdf", "b")))
	allow := e.refuse("b.pdf")
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err == nil {
		t.Fatal("filing did not fail")
	}
	allow()
	e.unlock("a.pdf")
	if list, err := e.svc.ListHeld(ctx); err != nil || len(list) != 1 || list[0].Filed != 1 {
		t.Errorf("held = %+v, %v", list, err)
	}
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 2); err != nil {
		t.Fatal(err)
	}
	if n := e.n(`SELECT count(*) FROM documents`); n != 2 {
		t.Errorf("documents = %d", n)
	}
}

func TestAFailedMessageCountsItsUnlockedPapersAsFiledBefore(t *testing.T) {
	e := newEnv(t)
	sum := sha256.Sum256(pdf("locked"))
	for _, q := range []string{
		`INSERT INTO mail_seen (mailbox, uidvalidity, uid, message_id, state, attempts, at) VALUES ('box', 1, 1, 'u3', 'pending', 1, 1)`,
		`INSERT INTO documents (collection_id, owner_id, title, filename, mime, sha256, source, source_detail, created_at, updated_at)
			VALUES (1, 1, 'a', 'a.pdf', 'application/pdf', '` + hex.EncodeToString(sum[:]) + `', 'email', 'd', 1, 1)`,
	} {
		if _, err := e.d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.unlock("a.pdf")
	hashes, err := json.Marshal([]string{hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := filedBefore(context.Background(), e.d.R, string(hashes), "box", 1, 1, "d"); err != nil || n != 1 {
		t.Errorf("filed before = %d, %v", n, err)
	}
}

func TestHeldMailIsCountedInTheArchiveByTheIndexOnTheHash(t *testing.T) {
	e := newEnv(t)
	rows, err := e.d.R.Query("EXPLAIN QUERY PLAN "+inArchiveSQL, "[]")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var a, b, c int
		var line string
		if err := rows.Scan(&a, &b, &c, &line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	got := strings.Join(plan, " | ")
	if !strings.Contains(got, "documents_sha256") || strings.Contains(got, "trashed_at") {
		t.Errorf("plan: %s", got)
	}
}
