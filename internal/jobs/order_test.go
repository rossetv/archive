package jobs

import (
	"context"
	"strings"
	"testing"
)

func TestTheNewestDocumentIsWorkedOnFirst(t *testing.T) {
	q := setup(t, 3)
	ctx := context.Background()
	var ids []int64
	add := func(doc int64, kind string) {
		t.Helper()
		id, err := q.Enqueue(ctx, nil, doc, kind, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	add(1, "ocr")
	add(3, "ocr")
	add(2, "ocr")
	add(3, "embed")
	// Neither a later due time nor an earlier job puts an older document first.
	if _, err := q.db.W.Exec(`UPDATE jobs SET run_after = 1000 WHERE id = ?`, ids[1]); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{ids[1], ids[3], ids[2], ids[0]} {
		j, ok, err := q.claim(ctx)
		if err != nil || !ok || j.ID != want {
			t.Fatalf("claimed job %d (%v, %v), want %d", j.ID, ok, err, want)
		}
	}
}

// The done jobs kept for a while must not be read to find the next one.
func TestClaimingDoesNotScanTheFinishedJobs(t *testing.T) {
	q := setup(t, 1)
	if _, err := q.db.W.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10000)
		INSERT INTO jobs (document_id, kind, state, created_at, updated_at) SELECT 1, 'k', 'done', 1, 1 FROM n`); err != nil {
		t.Fatal(err)
	}
	rows, err := q.db.R.Query(`EXPLAIN QUERY PLAN `+claimSQL, 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, step := range plan {
		if strings.HasPrefix(step, "SCAN") {
			t.Fatalf("claim reads every job:\n%s", strings.Join(plan, "\n"))
		}
	}
}
