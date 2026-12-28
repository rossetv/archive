package taxonomy_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestAnEditCanBeUndoneAfterItsAccountWasDeletedMadeAgainAndBroughtBack(t *testing.T) {
	for name, printed := range map[string]string{"an ID printed on the document": "1234-5678", "no ID printed on the document": ""} {
		t.Run(name, func(t *testing.T) {
			s, d := accountsSetup(t)
			run(t, d, `UPDATE document_values SET printed = '`+printed+`' WHERE document_id = 1`)
			account := func(c api.AttributeChange) api.PatchRequest {
				return api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": c}}
			}
			other, again := "AE-20417", "1234 5678"
			retyped := change(t, d, 1, account(api.AttributeChange{ID: &other}))
			gone := remove(t, s, "account", 1)
			change(t, d, 2, account(api.AttributeChange{ID: &again}))
			undo(t, s, admin, gone)

			revert(t, d, retyped)

			var got string
			if err := d.R.QueryRow(`SELECT printed FROM document_values WHERE document_id = 1
				AND value_id = (SELECT value_id FROM document_values WHERE document_id = 2)`).Scan(&got); err != nil || got != printed {
				t.Errorf("printed %q (%v), want %q on the account made again", got, err, printed)
			}
		})
	}
}
