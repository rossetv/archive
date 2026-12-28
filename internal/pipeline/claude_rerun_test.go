package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/ai"
)

// claudeRerun is rerun, asked for through Claude.
func (e *env) claudeRerun(t *testing.T, id int64, what string) {
	t.Helper()
	e.jobsIdle(t)
	claude := e.alex
	claude.ViaClaude = true
	if n, _, err := e.p.Rerun(context.Background(), claude, []int64{id}, what, 0); err != nil || n != 1 {
		t.Fatalf("rerun %s: %d, %v", what, n, err)
	}
}

// filedBeforeARule is a ready document in the default collection and a rule,
// made since, that files it in Health (9).
func (e *env) filedBeforeARule(t *testing.T) int64 {
	t.Helper()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.exec(t, `INSERT INTO collections (id, name) VALUES (9, 'Health'), (10, 'House')`)
	e.exec(t, `INSERT INTO collection_rules (id, position, kind, value, collection_id) VALUES (5, 1, 'ai', 'medical letters', 9)`)
	e.fake.set("matched_collection_rules", []int64{5})
	return id
}

// refiled waits for the rerun to end, which gives the title, and returns the
// name of the document's collection.
func (e *env) refiled(t *testing.T, id int64, title string) string {
	t.Helper()
	e.until(t, `SELECT title FROM documents WHERE id = ?`, []any{id}, title)
	e.jobsIdle(t)
	return e.str(t, `SELECT c.name FROM documents d JOIN collections c ON c.id = d.collection_id WHERE d.id = ?`, id)
}

func TestAFiledDocumentClaudeRunsAgainKeepsItsCollection(t *testing.T) {
	for _, what := range []string{"classify", "text"} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.filedBeforeARule(t)
			e.fake.set("title", "Read again")
			e.claudeRerun(t, id, what)
			if got := e.refiled(t, id, "Read again"); got != "Documents" {
				t.Errorf("moved to %s", got)
			}
		})
	}
}

func TestAWaitingDocumentClaudeRunsAgainIsFiledByTheRules(t *testing.T) {
	e := newEnv(t, 0)
	id := e.filedBeforeARule(t)
	e.exec(t, `UPDATE documents SET awaiting_rules = 1`)
	e.fake.set("title", "Read again")
	e.claudeRerun(t, id, "classify")
	if got := e.refiled(t, id, "Read again"); got != "Health" {
		t.Errorf("filed in %s, want Health", got)
	}
}

func TestTheLatestToAskForARerunDecidesWhetherTheRulesFileItAgain(t *testing.T) {
	e := newEnv(t, 0)
	id := e.filedBeforeARule(t)
	e.fake.set("title", "First")
	e.rerun(t, id, "classify")
	if got := e.refiled(t, id, "First"); got != "Health" {
		t.Fatalf("a person's rerun filed it in %s, want Health", got)
	}
	e.exec(t, `UPDATE collection_rules SET collection_id = 10`)
	e.fake.set("title", "Second")
	e.claudeRerun(t, id, "classify")
	if got := e.refiled(t, id, "Second"); got != "Health" {
		t.Errorf("Claude's rerun moved it to %s", got)
	}
	e.fake.set("title", "Third")
	e.rerun(t, id, "classify")
	if got := e.refiled(t, id, "Third"); got != "House" {
		t.Errorf("a person's later rerun left it in %s, want House", got)
	}
}

func TestClaudesRerunStartedAgainByArchiveKeepsTheCollection(t *testing.T) {
	e := newEnv(t, 0)
	s := e.scripted(t)
	id := e.filedBeforeARule(t)
	e.answers(s, "", noCredit)
	e.claudeRerun(t, id, "classify")
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	// The entry Archive makes when it reads a document again by itself.
	e.exec(t, `INSERT INTO history (document_id, at, field) VALUES (?, 1, 'reread')`, id)
	e.answers(s, "", "")
	e.fake.set("title", "Read again")
	e.p.RestartStopped(context.Background(), ai.OpenAI)
	if got := e.refiled(t, id, "Read again"); got != "Documents" {
		t.Errorf("moved to %s", got)
	}
}
