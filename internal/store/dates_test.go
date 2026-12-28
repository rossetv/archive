package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestEditRefusesImpossibleDatesButKeepsStoredOnes(t *testing.T) {
	s := filed(t)
	if _, err := s.db.W.Exec(`UPDATE documents SET doc_date = '0026-06-15', sender_id = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	edit := func(r api.PatchRequest) error {
		return s.db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := s.newEditor(context.Background(), tx, alex, "").edit(1, r)
			return err
		})
	}
	str := func(v string) *string { return &v }
	for _, bad := range []string{"9999-01-01", "1899-12-31", "2025-02-30"} {
		if err := edit(api.PatchRequest{Date: str(bad)}); err == nil {
			t.Errorf("date %s accepted", bad)
		}
	}
	if err := edit(api.PatchRequest{Title: str("Boiler service"), Date: str("0026-06-15")}); err != nil {
		t.Fatalf("saving a title beside a stored date: %v", err)
	}
	var date string
	if err := s.db.R.QueryRow("SELECT doc_date FROM documents WHERE id = 1").Scan(&date); err != nil || date != "0026-06-15" {
		t.Fatalf("date = %q %v", date, err)
	}
}
