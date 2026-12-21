package web

import (
	"fmt"
	"strings"
	"testing"
)

func TestScopedAdminRenamingOntoANameUsedOnlyOnHiddenDocumentsIsToldTheNameCannotBeUsed(t *testing.T) {
	e := newSettingsEnv(t)
	ins := func(doc string, name string) int64 {
		res, err := e.f.DB.W.Exec(`INSERT INTO senders (name) VALUES (?)`, name)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := e.f.DB.W.Exec(`UPDATE documents SET sender_id = ? WHERE id = ?`, id, doc); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine := ins(fmt.Sprint(e.f.AlexDoc), "Acme Energy")
	ins(fmt.Sprint(e.f.SamDoc), "Hidden Supplier")
	rec := e.do(e.f.Alex, "POST", fmt.Sprintf("/api/taxonomy/sender/%d/rename", mine), `{"name":"Hidden Supplier"}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "that name can't be used") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
