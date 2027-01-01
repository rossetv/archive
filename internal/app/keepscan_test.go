package app

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/ingest"
)

func TestKeepScanIsMadeByArchiveAndTheDroppedFileIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.app.DB.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	until := func(q, want string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(120 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if err := f.app.DB.R.QueryRowContext(ctx, q).Scan(&got); err == nil && got == want {
				return
			}
		}
		t.Fatalf("%s = %q, want %q", q, got, want)
	}
	// Only someone who may delete could be asked, and so may Archive choose for them.
	exec("UPDATE groups SET perms = perms | ?", int64(authz.Trash))

	const bill = "Quarterly electricity bill from Acme Energy for the flat on Linden Row, account 4471, total 84.20, due 1 March 2026. " +
		"Your meter was read at the end of the quarter and the amount will be collected by direct debit from the account you gave us. " +
		"Please keep this bill for your records and contact us with any question about the charges or the tariff."
	dropped := textPDF(bill + " ")
	first := f.upload(t, "first.pdf", textPDF(bill))
	f.settled(t, f.alex, first)
	second := f.upload(t, "second.pdf", dropped)
	// The fake AI's answer to a look says nothing, so the question is left open.
	until("SELECT state || ' ' || untried FROM copy_pairs", "open 0")
	exec(`UPDATE copy_pairs SET untried = 1, look = '{"judged":true,"certain":true,"whole":true,"better":"same",
		"new":{"pages":1,"typed":true},"old":{"pages":1,"typed":true}}'`)
	f.app.Copies.Wake()

	until("SELECT state || ' ' || answer FROM copy_pairs", "answered old")
	until("SELECT group_concat((trashed_at IS NOT NULL) || ' ' || (trashed_by IS NULL), ',' ORDER BY id) FROM documents", "0 1,1 1")
	res, err := f.app.Ingest.Ingest(ctx, f.alex, ingest.Input{Reader: bytes.NewReader(dropped), Filename: "again.pdf", Source: "upload"})
	if err != nil || !res.Duplicate || res.DocumentID != first {
		t.Errorf("added again: %+v, %v; dropped %d", res, err, second)
	}
}
