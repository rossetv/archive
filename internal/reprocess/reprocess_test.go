package reprocess

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

var (
	ctx   = context.Background()
	noon  = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	boss  = authz.Principal{UserID: 1, Perms: authz.View | authz.ManageSettings, AllCollections: true}
	mine  = authz.Principal{UserID: 2, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}
	other = authz.Principal{UserID: 1, Perms: authz.View | authz.Edit, AllCollections: true}
)

const (
	british = "Always write in British English"
	short   = "Keep titles short"
	// A million tokens a document at 3.3 bytes a token.
	docBytes = 3_300_000
)

// filer fakes the pipeline: every document not in the Trash is gone through.
type filer struct {
	Filer
	t        *testing.T
	d        *db.DB
	provider ai.Provider
	model    string
	noKey    bool
	scope    Scope
	scopeErr error
	bytes    int64 // a document
}

func (f *filer) Ready(context.Context) (ai.Provider, string, bool, error) {
	return f.provider, f.model, !f.noKey, nil
}

func (f *filer) Scope(context.Context, []string) (Scope, error) { return f.scope, f.scopeErr }

func (f *filer) Size(ctx context.Context, p authz.Principal, _ Subject, _ Scope) (Size, error) {
	vis, args := authz.Visible(p, "d", authz.Live)
	var s Size
	err := f.d.R.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM documents WHERE trashed_at IS NULL), count(*) FROM documents d WHERE "+vis, args...).
		Scan(&s.Documents, &s.Seen)
	s.Bytes = f.bytes * int64(s.Documents)
	return s, err
}

func (f *filer) Choose(ctx context.Context, tx *sql.Tx, run Run) (int, error) {
	r, err := tx.ExecContext(ctx, `INSERT INTO reprocess_documents (run_id, document_id) SELECT ?, id FROM documents WHERE trashed_at IS NULL`, run.ID)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return int(n), err
}

type world struct {
	t       *testing.T
	d       *db.DB
	s       *Service
	f       *filer
	clock   time.Time
	skipped []api.SkippedDocument
	undoer  authz.Principal
}

// newWorld has documents 1 to 3 in collection 1, 4 in collection 2 and 5 in the
// Trash, two instructions and the attribute "country".
func newWorld(t *testing.T) *world {
	t.Helper()
	t.Parallel()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	w := &world{t: t, d: d, clock: noon}
	w.f = &filer{t: t, d: d, provider: ai.OpenAI, model: "gpt-6-luna", bytes: docBytes,
		scope: Scope{Details: []string{"title"}}}
	w.s = &Service{DB: d, Filer: w.f, Now: func() time.Time { return w.clock },
		RunCounts: func(ctx context.Context, p authz.Principal, batch string) (n int, err error) {
			vis, args := authz.Visible(p, "d", authz.Live)
			err = d.R.QueryRowContext(ctx, "SELECT count(*) FROM documents d WHERE "+vis+
				" AND d.id IN (SELECT document_id FROM history WHERE batch = ?)", append(args, batch)...).Scan(&n)
			return n, err
		},
		UndoRun: func(ctx context.Context, p authz.Principal, batch string) ([]api.SkippedDocument, error) {
			w.undoer = p
			_, err := d.W.ExecContext(ctx, `UPDATE history SET undone_at = 1 WHERE batch = ? AND document_id NOT IN (SELECT value FROM json_each(?))`,
				batch, w.skippedIDs())
			if err != nil {
				return nil, err
			}
			_, err = d.W.ExecContext(ctx, `UPDATE reprocess_runs SET state = 'ended', why = 'undone', ended_at = COALESCE(ended_at, 1), undone_at = 1
				WHERE batch = ?`, batch)
			return w.skipped, err
		},
	}
	w.exec(`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1), (2, 'sam@example.com', 'Sam', 1)`)
	w.exec(`INSERT INTO collections (id, name) VALUES (1, 'Household'), (2, 'Robin')`)
	for id := 1; id <= 5; id++ {
		w.exec(`INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, size, pages, source, created_at, updated_at)
			VALUES (?, ?, 1, 'Bill', 'ready', 'f.pdf', 'application/pdf', ?, 1, 1, 'upload', 1, 1)`, id, 1+id/4*(5-id), strings.Repeat("a", 64))
	}
	w.exec(`UPDATE documents SET trashed_at = 5 WHERE id = 5`)
	w.exec(`INSERT INTO classification_rules (position, text) VALUES (1, ?), (2, ?)`, british, short)
	w.exec(`INSERT INTO attributes (key, name, kind, rule, position, made_at) VALUES ('country', 'Country', 'text', 'Where it was issued', 99, 1)`)
	return w
}

func (w *world) skippedIDs() string {
	ids := []int64{}
	for _, s := range w.skipped {
		ids = append(ids, s.ID)
	}
	raw, _ := json.Marshal(ids)
	return string(raw)
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.d.W.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func (w *world) count(q string, args ...any) (n int64) {
	w.t.Helper()
	if err := w.d.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return n
}

var (
	fillCountry = Subject{Key: "country", Way: "fill"}
	redoBritish = Subject{Rules: []string{british}}
)

func (w *world) estimate(subjects ...Subject) api.Estimate {
	w.t.Helper()
	e, err := w.s.Estimate(ctx, boss, subjects)
	if err != nil {
		w.t.Fatal(err)
	}
	return e
}

func (w *world) start(subjects ...Subject) []api.Run {
	w.t.Helper()
	runs, err := w.s.Start(ctx, boss, subjects, w.estimate(subjects...).Agreed)
	if err != nil {
		w.t.Fatal(err)
	}
	return runs
}

func (w *world) run(id int64) Run {
	w.t.Helper()
	r, err := Get(ctx, w.d.R, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) show(p authz.Principal, id int64) api.Run {
	w.t.Helper()
	list, err := w.s.List(ctx, p)
	if err != nil {
		w.t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(r api.Run) bool { return r.ID == id })
	if i < 0 {
		w.t.Fatalf("run %d is not listed", id)
	}
	return list[i]
}

// answered marks documents as asked and answered at a cost each.
func (w *world) answered(run int64, cost int64, docs ...int64) {
	w.t.Helper()
	for _, doc := range docs {
		w.exec(`UPDATE reprocess_documents SET state = 'done', bytes = 100 WHERE run_id = ? AND document_id = ?`, run, doc)
		w.exec(`UPDATE reprocess_runs SET cost = cost + ?, input_tokens = input_tokens + 1000000, billed = billed + 1 WHERE id = ?`, cost, run)
	}
}

// changed writes what a run that changed the document leaves in history.
func (w *world) changed(run, doc int64) {
	w.t.Helper()
	w.exec(`INSERT INTO history (document_id, at, field, batch) VALUES (?, 1, 'title', ?)`, doc, w.run(run).Batch)
}

func (w *world) stop(id int64) api.Run {
	w.t.Helper()
	r, _, err := w.s.Stop(ctx, boss, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}
