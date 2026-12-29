package query_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// reader sees collection 1 alone (documents 1 and 4) and owns nothing.
var reader = authz.Principal{UserID: 3, Collections: []int64{1}}

// seedAttributes is six documents of seed, with every ready-made attribute on and
// a several-names one of the household's own, keyed "a100".
func seedAttributes(t testing.TB) (*db.DB, attributes.Set) {
	t.Helper()
	d := seed(t, 6)
	for _, q := range []string{
		`UPDATE attributes SET enabled = 1`,
		// Origin's own two, so that the ids below are free.
		`DELETE FROM attribute_values`,
		`INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (100, 'a100', 'Club', 'several', 100, 1)`,
		`INSERT INTO attribute_values (id, attribute_id, name)
			SELECT v.column1, a.id, v.column2 FROM (VALUES (1,'1234 5678'), (2,'AE-20417'), (3,'8841 2207')) v
			JOIN attributes a ON a.key = 'account'`,
		`INSERT INTO attribute_values (id, attribute_id, name) VALUES (11, 100, 'Chess'), (12, 100, 'Choir'), (13, 100, 'Rowing')`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one)
			SELECT v.column1, a.id, v.column2, 1 FROM (VALUES (1,1), (2,1), (4,1), (3,2), (5,3)) v
			JOIN attributes a ON a.key = 'account'`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one)
			VALUES (1,100,11,0), (2,100,11,0), (2,100,12,0), (4,100,12,0), (5,100,13,0)`,
		`INSERT INTO document_details (document_id, attribute_id, amount, currency)
			SELECT v.column1, a.id, v.column2, v.column3 FROM (VALUES (1,10000,'GBP'), (2,20000,'EUR'), (4,30000,'GBP'),
				(3,50000,''), (5,40000,'USD'), (6,60000,'USD')) v JOIN attributes a ON a.key = 'amount'`,
		`INSERT INTO document_details (document_id, attribute_id, text)
			SELECT v.column1, a.id, v.column2 FROM (VALUES (1,'2027-01-04'), (2,'2027-02-01'), (4,'2027-01-31')) v
			JOIN attributes a ON a.key = 'due'`,
		`INSERT INTO document_details (document_id, attribute_id, text)
			SELECT 2, id, '2030-06-30' FROM attributes WHERE key = 'expires'`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return d, load(t, d)
}

func load(t testing.TB, d *db.DB) attributes.Set {
	t.Helper()
	set, err := attributes.Load(context.Background(), d.R)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func parseWith(t *testing.T, set attributes.Set, q string) query.Filter {
	t.Helper()
	v, _ := url.ParseQuery(q)
	f, err := query.ParseWith(v, set)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func attribute(t *testing.T, set attributes.Set, key string) attributes.Attribute {
	t.Helper()
	a, ok := set.ByKey(key)
	if !ok {
		t.Fatalf("no attribute %q", key)
	}
	return a
}

// counts is the facet of a list attribute as "name:count", in its order, with
// "#id" for a row that has no name.
func counts(t *testing.T, d *db.DB, p authz.Principal, f query.Filter, a attributes.Attribute) []string {
	t.Helper()
	q, args, err := query.AttributeFacetSQL(p, f, a)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.R.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id int64
		var name string
		var n int
		if err := rows.Scan(&id, &name, &n); err != nil {
			t.Fatal(err)
		}
		if name == "" {
			name = fmt.Sprintf("#%d", id)
		}
		out = append(out, fmt.Sprintf("%s:%d", name, n))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// hasRange reports whether a date or amount attribute has any value, and its currency.
func hasRange(t *testing.T, d *db.DB, p authz.Principal, f query.Filter, a attributes.Attribute) (bool, string) {
	t.Helper()
	q, args, err := query.RangeFacetSQL(p, f, a)
	if err != nil {
		t.Fatal(err)
	}
	var currency string
	switch err := d.R.QueryRow(q, args...).Scan(&currency); err {
	case nil:
		return true, currency
	case sql.ErrNoRows:
		return false, ""
	default:
		t.Fatalf("%s: %v", q, err)
		return false, ""
	}
}

func TestAttributeFiltersNarrowTheList(t *testing.T) {
	d, set := seedAttributes(t)
	for _, c := range []struct {
		q    string
		want []int64
	}{
		{"account=2&account=3", []int64{3, 5}},
		{"a100=11&a100=13", []int64{1, 2, 5}},
		{"account=1&a100=12", []int64{2, 4}},
		{"account=1&sender=1", []int64{1}},
		{"amount.from=20&amount.to=30", []int64{2, 4}},
		{"amount.from=%C2%A340", []int64{3, 5, 6}},
		{"amount.to=10.00", []int64{1}},
		{"due.from=2027-01-04&due.to=2027-01-31", []int64{1, 4}},
		{"due.to=2027-01-30&amount.from=10", []int64{1}},
		{"a100=999", nil},
	} {
		got := docIDs(t, d, all, parseWith(t, set, c.q), query.SortOldest, 100, nil)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.q, got, c.want)
		}
	}
}

func TestAFilterOfAnAttributeThatIsOffOrDeletedIsIgnored(t *testing.T) {
	d, _ := seedAttributes(t)
	if _, err := d.W.Exec(`UPDATE attributes SET enabled = 0 WHERE key IN ('sender', 'type', 'person', 'tag', 'account', 'amount');
		UPDATE attributes SET deleted_at = 1 WHERE key IN ('a100', 'due')`); err != nil {
		t.Fatal(err)
	}
	set := load(t, d)
	// Even a value that cannot be read, since an old link is all it can come from.
	f := parseWith(t, set, "sender=1&type=x&person=1&tag=1&account=1&amount.from=lots&a100=11&due.from=2027-01-01&nobody=1")
	if got := docIDs(t, d, all, f, query.SortOldest, 100, nil); len(got) != 6 {
		t.Fatalf("got %v, want all six", got)
	}
}

func TestFreeTextHasNoFilter(t *testing.T) {
	_, set := seedAttributes(t)
	if f := parseWith(t, set, "note=1&number=1&number.from=2"); len(f.Attributes) != 0 {
		t.Fatalf("%+v", f.Attributes)
	}
}

func TestParseWithRefusesWhatItCannotRead(t *testing.T) {
	_, set := seedAttributes(t)
	for q, want := range map[string]string{
		"account=0":                               "",
		"a100=chess":                              "",
		"sender=x":                                "",
		"due.from=4+Jan":                          "",
		"due.to=2027-13-01":                       "",
		"amount.from=lots":                        "",
		"due.from=2027-02-01&due.to=2027-01-01":   "from is after to",
		"amount.from=20&amount.to=19.99":          "from is after to",
		"from=2027-02-01&to=2027-01-01&account=1": "from is after to",
	} {
		v, _ := url.ParseQuery(q)
		_, err := query.ParseWith(v, set)
		if err == nil || want != "" && err.Error() != want {
			t.Errorf("%q: %v", q, err)
		}
	}
}

func TestAttributeCountsLeaveOutTheirOwnChoiceOnly(t *testing.T) {
	d, set := seedAttributes(t)
	account, club := attribute(t, set, "account"), attribute(t, set, "a100")
	f := parseWith(t, set, "account=2&a100=13")
	if got, want := counts(t, d, all, f, account), []string{"#3:1"}; !slices.Equal(got, want) {
		t.Errorf("accounts under a club: %v, want %v", got, want)
	}
	if got := counts(t, d, all, f, club); got != nil {
		t.Errorf("clubs under an account with none: %v", got)
	}
	// Sender 1 sent documents 1 and 6, so only the first account is left.
	if got, want := counts(t, d, all, parseWith(t, set, "sender=1&account=2"), account), []string{"#1:1"}; !slices.Equal(got, want) {
		t.Errorf("accounts under a sender: %v, want %v", got, want)
	}
	// The other facets are counted under the attribute's choice.
	senders := facetRows(t, d, all, parseWith(t, set, "account=2"), query.FacetSender)
	if len(senders) != 1 || senders[0].ID != 3 {
		t.Errorf("senders under an account: %v", senders)
	}
}

func TestEveryListAttributeIsCounted(t *testing.T) {
	d, set := seedAttributes(t)
	for key, want := range map[string]string{"sender": "Sender 1:2", "type": "Type 1:2", "person": "Person 2:3", "tag": "red:3", "account": "#1:3"} {
		got := counts(t, d, all, query.Filter{}, attribute(t, set, key))
		if len(got) == 0 || got[0] != want {
			t.Errorf("%s: %v, want %s first", key, got, want)
		}
	}
	for _, key := range []string{"note", "amount", "due"} {
		if _, _, err := query.AttributeFacetSQL(all, query.Filter{}, attribute(t, set, key)); err == nil {
			t.Errorf("%s has no values to count", key)
		}
	}
	for _, key := range []string{"note", "account"} {
		if _, _, err := query.RangeFacetSQL(all, query.Filter{}, attribute(t, set, key)); err == nil {
			t.Errorf("%s has no range", key)
		}
	}
}

func TestNothingOfAHiddenDocumentIsCounted(t *testing.T) {
	d, set := seedAttributes(t)
	for key, want := range map[string][]string{
		"account": {"#1:2"},
		"a100":    {"Chess:1", "Choir:1"},
		"sender":  {"Sender 1:1", "Sender 4:1"},
	} {
		// Picking a value that only hidden documents carry changes nothing.
		f := parseWith(t, set, map[string]string{"account": "account=3", "a100": "a100=13", "sender": "sender=2"}[key])
		if got := counts(t, d, reader, f, attribute(t, set, key)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
	if got := docIDs(t, d, reader, parseWith(t, set, "account=3"), query.SortOldest, 100, nil); len(got) != 0 {
		t.Errorf("hidden documents listed: %v", got)
	}
	if found, _ := hasRange(t, d, reader, query.Filter{}, attribute(t, set, "expires")); found {
		t.Error("a date on a hidden document is told of")
	}
	// USD is the currency of hidden documents alone, and as frequent as GBP among all.
	if _, currency := hasRange(t, d, reader, query.Filter{}, attribute(t, set, "amount")); currency != "GBP" {
		t.Errorf("currency %q", currency)
	}
	// Document 4 is the one dated paper the reader sees; hidden ones are dated before and after it.
	var first, last string
	sql, args := query.DateRangeSQL(reader, query.Filter{})
	if err := d.R.QueryRow(sql, args...).Scan(&first, &last); err != nil {
		t.Fatal(err)
	}
	if first != "2024-04-04" || last != "2024-04-04" {
		t.Errorf("dates from %s to %s", first, last)
	}
}

func TestAnAccountIsNotNamedByAnIDOfAHiddenDocument(t *testing.T) {
	d, set := seedAttributes(t)
	// The account is kept under an ID that only document 2, hidden, prints.
	if _, err := d.W.Exec(`UPDATE document_values SET printed = CASE document_id WHEN 2 THEN '1234 5678' ELSE 'AE-7' END
		WHERE value_id = 1 AND attribute_id = (SELECT id FROM attributes WHERE key = 'account')`); err != nil {
		t.Fatal(err)
	}
	// "#1" is a row with an empty name.
	if got, want := counts(t, d, reader, query.Filter{}, attribute(t, set, "account")), []string{"#1:2"}; !slices.Equal(got, want) {
		t.Errorf("accounts: %v, want %v", got, want)
	}
}

func TestARangeIsOfferedWhenADocumentHasAValue(t *testing.T) {
	d, set := seedAttributes(t)
	amount, due := attribute(t, set, "amount"), attribute(t, set, "due")
	// Its own range does not count against it.
	if found, currency := hasRange(t, d, all, parseWith(t, set, "amount.from=1000"), amount); !found || currency != "GBP" {
		t.Errorf("amount: %v %q", found, currency)
	}
	if found, currency := hasRange(t, d, all, parseWith(t, set, "account=1"), due); !found || currency != "" {
		t.Errorf("due: %v %q", found, currency)
	}
	if found, _ := hasRange(t, d, all, parseWith(t, set, "account=3"), due); found {
		t.Error("due offered where no document that matches has one")
	}
	// An unknown currency is only named when no other is.
	if found, currency := hasRange(t, d, all, parseWith(t, set, "account=2"), amount); !found || currency != "" {
		t.Errorf("amount without a currency: %v %q", found, currency)
	}
}

// The page sends what it read as a plain figure, whose dot is the decimal mark
// whatever the currency; what somebody typed with separators is still read.
func TestAPlainAmountIsReadAsWritten(t *testing.T) {
	_, set := seedAttributes(t)
	for figure, want := range map[string]int64{"12.345": 12345, "-1.234": -1234, "12345": 12345000, "1,234": 1234000, "1.234,50": 1234500} {
		f := parseWith(t, set, url.Values{"amount.from": {figure}}.Encode())
		if got := *f.Attributes[0].Min; got != want {
			t.Errorf("%s: %d, want %d", figure, got, want)
		}
	}
}
