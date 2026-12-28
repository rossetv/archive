package web

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

func TestClaudesConfirmationReadsAsOneInTheConnectorActivity(t *testing.T) {
	e := newSettingsEnv(t)
	if err := e.f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, 5, ?, 1, 'confirmed')`, e.f.AlexDoc, e.f.Alex)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if body := e.ok(t, 200, "GET", "/api/connector", ""); !strings.Contains(body, "Marked "+alexTitle+" as looking right") {
		t.Errorf("activity: %s", body)
	}
}
