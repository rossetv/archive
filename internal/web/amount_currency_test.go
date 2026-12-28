package web

import (
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestAnAmountTypedWithNoCurrencyTakesTheOneMostUsedThatTheWriterSees(t *testing.T) {
	e := newAttrEnv(t)
	bills, fees, deposit := e.add(t, "Bill", "amount"), e.add(t, "Fee", "amount"), e.add(t, "Deposit", "amount")
	write := func(doc int64, key, figure, currency string) {
		t.Helper()
		e.ok(t, 200, "PATCH", docPath(doc, ""), fmt.Sprintf(`{"attributes":{%q:{"amount":{"figure":%q,"currency":%q}}}}`, key, figure, currency))
	}
	kept := func(key, currency string) {
		t.Helper()
		doc := decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, ""), nil))
		for _, v := range doc.Attributes {
			if v.Key == key {
				if v.Amount.Currency != currency {
					t.Errorf("%s is kept in %q, want %q", key, v.Amount.Currency, currency)
				}
				return
			}
		}
		t.Errorf("%s is not on the document", key)
	}

	write(e.AlexDoc, bills, "150", "")
	kept(bills, "")
	write(e.SamDoc, bills, "10", "GBP")
	write(e.SamDoc, fees, "10", "GBP")
	write(e.AlexDoc, deposit, "150", "")
	kept(deposit, "GBP")
	// The attribute's own comes before the household's.
	write(e.SamDoc, deposit, "10", "CHF")
	write(e.AlexDoc, deposit, "", "")
	write(e.AlexDoc, deposit, "150", "")
	kept(deposit, "CHF")
	// A typed one wins.
	write(e.AlexDoc, deposit, "150", "EUR")
	kept(deposit, "EUR")

	// What is on a document the writer may not see has no say, nor what is in Trash.
	write(e.AlexDoc, deposit, "", "")
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	write(e.AlexDoc, deposit, "150", "")
	kept(deposit, "")
	write(e.AlexDoc, deposit, "", "")
	e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
	e.trashDoc(t, e.SamDoc)
	write(e.AlexDoc, deposit, "150", "")
	kept(deposit, "")
}
