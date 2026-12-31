package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

// run is exec with values for its placeholders.
func run(t *testing.T, s *Store, q string, args ...any) {
	t.Helper()
	if _, err := s.db.W.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func loadSet(t *testing.T, s *Store) attributes.Set {
	t.Helper()
	set, err := attributes.Load(context.Background(), s.db.R)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func attributeID(t *testing.T, s *Store, key string) int64 {
	t.Helper()
	return one[int64](t, s, "SELECT id FROM attributes WHERE key = ?", key)
}

func document(t *testing.T, s *Store, doc int64) api.DocumentResponse {
	t.Helper()
	got, err := s.Get(context.Background(), filer, doc)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// inReview puts a document in Review for these doubts, as filing does.
func inReview(t *testing.T, s *Store, doc int64, doubts string) {
	t.Helper()
	run(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'unsure', doubts = ? WHERE id = ?", doubts, doc)
	run(t, s, "UPDATE documents SET doubt = 1 WHERE id = ?", doc)
}

func accountValue(t *testing.T, s *Store, id string) int64 {
	t.Helper()
	return one[int64](t, s, "SELECT value_id FROM attribute_ids WHERE shown = ?", id)
}

func TestAReaderOfOneCollectionSeesNoSenderOrIDOfAHiddenDocument(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	run(t, s, "UPDATE attributes SET on_rows = 0")
	run(t, s, "UPDATE attributes SET on_rows = 1 WHERE key = 'account'")
	// One account on a hidden document from a sender of its own, then on alex's
	// document with no sender; another, named by hand, on a hidden one alone.
	file(t, s, 6, set("account", api.AttributeChange{IDs: []string{"9988 7766", "AE-20417"}}))
	do(t, s, 3, typedID("AE-20417"))
	run(t, s, "INSERT INTO senders (id, name) VALUES (12, 'Umbrella Bank')")
	run(t, s, "UPDATE documents SET sender_id = 12 WHERE id = 7")
	run(t, s, "INSERT INTO attribute_values (id, attribute_id, name, own_name) VALUES (900, ?, 'GX-55501', 'Globex flat')", attributeID(t, s, "account"))
	run(t, s, "INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, 'GX55501', 900, 'GX-55501')", attributeID(t, s, "account"))
	run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (7, ?, 900, 1, 'GX-55501')", attributeID(t, s, "account"))
	run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'ref AE-20417 and GX-55501', 'layer')")
	inReview(t, s, 9, fmt.Sprintf(`[{"field":"account","why":"two","accounts":[{"value":%d,"ids":["AE-20417"]},{"value":900,"ids":["GX-55501"]}]}]`,
		accountValue(t, s, "AE-20417")))

	seen := func(who string) string {
		t.Helper()
		p := alex
		if who == "everyone" {
			// "Globex flat" is only on a trashed document.
			p = filer
			p.Perms |= authz.Trash
		}
		var all []any
		for _, id := range []int64{3, 9} {
			got, err := s.Get(ctx, p, id)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, got)
		}
		list, err := s.List(ctx, p, query.Filter{}, query.SortNewest, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		facets, err := s.Facets(ctx, p, query.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		a, _ := loadSet(t, s).ByKey("account")
		accounts, err := s.Accounts(ctx, p, a)
		if err != nil {
			t.Fatal(err)
		}
		review, err := s.Review(ctx, p, 9)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(append(all, list.Documents, facets.Attributes, accounts, review))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	got := seen("alex")
	for _, hidden := range []string{"9988", "Sam Only", "Globex flat", "Umbrella"} {
		if strings.Contains(got, hidden) {
			t.Errorf("alex is told of %q in %s", hidden, got)
		}
		if hidden != "Umbrella" && !strings.Contains(seen("everyone"), hidden) {
			t.Errorf("nobody is told of %q, so this proves nothing", hidden)
		}
	}
	a, _ := loadSet(t, s).ByKey("account")
	accounts, err := s.Accounts(ctx, alex, a)
	if err != nil {
		t.Fatal(err)
	}
	want := []Account{{ID: accountValue(t, s, "AE-20417"), IDs: []string{"AE-20417"}, Count: 1, Hidden: true}}
	if !reflect.DeepEqual(accounts, want) {
		t.Errorf("alex's accounts = %+v, want %+v", accounts, want)
	}
	review, err := s.Review(ctx, alex, 9)
	if err != nil {
		t.Fatal(err)
	}
	d := review.Doubts[0]
	if d.Guess == nil || d.Guess.Value != "AE-20417" || d.Guess.Page != 1 || len(d.Others) != 1 || d.Others[0].Value != "GX-55501" || d.Others[0].Page != 1 {
		t.Errorf("alex is asked %+v %+v", d.Guess, d.Others)
	}
}

func TestAnAccountIsOfferedOnlyWhereTheDocumentPrintsItsID(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	run(t, s, "INSERT INTO senders (id, name) VALUES (12, 'Umbrella Bank')")
	run(t, s, "UPDATE documents SET sender_id = 12 WHERE id = 6")
	file(t, s, 6, typedID("AE-20417"))
	known := fmt.Sprintf(`{"value":%d,"ids":["AE-20417"]}`, accountValue(t, s, "AE-20417"))
	run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'ref AE-20418', 'ai')")
	const near = "It is one character off one you have."
	ask := func(accounts string) {
		t.Helper()
		inReview(t, s, 9, fmt.Sprintf(`[{"field":"account","why":%q,"value":"AE-20417","printed":"AE-20417","others":[{"value":"AE-20417"}],"accounts":[%s]}]`, near, accounts))
		// The reason kept on a document never tells of a near account.
		run(t, s, "UPDATE documents SET reason = ? WHERE id = 9", ReasonMisread)
		run(t, s, "UPDATE documents SET doubt = 1 WHERE id = 9")
	}
	offered := func(p authz.Principal) (got []string, shown string) {
		t.Helper()
		doc, err := s.Get(ctx, p, 9)
		if err != nil {
			t.Fatal(err)
		}
		review, err := s.Review(ctx, p, 9)
		if err != nil {
			t.Fatal(err)
		}
		if len(review.Doubts) != 1 {
			t.Fatalf("user %d is asked %+v", p.UserID, review.Doubts)
		}
		for _, c := range review.Doubts[0].Candidates() {
			got = append(got, c.Value)
		}
		b, err := json.Marshal([]any{doc, review})
		if err != nil {
			t.Fatal(err)
		}
		return got, string(b)
	}

	for _, c := range []struct {
		accounts string
		want     []string
	}{
		{`{"ids":["AE-20418"]},` + known, []string{"AE-20418"}},
		{known + `,{"ids":["AE-20418"]}`, []string{"AE-20418"}}, // as asked by earlier versions
		{known, nil},
		{`{"ids":["GX-30002"]},{"ids":["AE-20418"]}`, []string{"AE-20418"}},
		{`{"ids":["AE-2041"]},{"ids":["AE-20418"]}`, []string{"AE-20418"}}, // only a part of what is printed
	} {
		ask(c.accounts)
		got, shown := offered(alex)
		if !slices.Equal(got, c.want) || strings.Contains(shown, "AE-20417") || strings.Contains(shown, "Umbrella") {
			t.Errorf("alex is offered %q, want %q, in %s", got, c.want, shown)
		}
		// Only who may see the account it is near is told that there is one.
		if strings.Contains(c.accounts, known) && strings.Contains(shown, near) {
			t.Errorf("alex is told of an account out of sight, in %s", shown)
		}
		if got, shown := offered(filer); !slices.Equal(got, c.want) || strings.Contains(shown, "AE-20417") || !strings.Contains(shown, near) {
			t.Errorf("who sees both is offered %q, want %q, in %s", got, c.want, shown)
		}
	}

	run(t, s, "UPDATE pages SET text = 'ref AE 20417' WHERE document_id = 9")
	ask(known)
	if got, shown := offered(alex); !slices.Equal(got, []string{"AE-20417"}) || strings.Contains(shown, "Umbrella") || !strings.Contains(shown, near) {
		t.Errorf("alex is offered %q of a document that prints it, in %s", got, shown)
	}
}

func TestAnAccountsChoicesCarryTheirID(t *testing.T) {
	s := attrStore(t)
	run(t, s, "UPDATE documents SET sender_id = 10 WHERE id = 3")
	file(t, s, 3, typedID("1234 5678"))
	doubt := fmt.Sprintf(`[{"field":"account","why":"two","accounts":[{"value":%d,"ids":["1234 5678"]},{"ids":["AE-20417"]}]}]`,
		accountValue(t, s, "1234 5678"))
	// Document 3 has the account already and document 9 none.
	for _, doc := range []int64{3, 9} {
		run(t, s, "INSERT OR REPLACE INTO pages (document_id, page, text, source) VALUES (?, 1, '1234 5678 or AE-20417', 'ai')", doc)
		inReview(t, s, doc, doubt)
		review, err := s.Review(context.Background(), filer, doc)
		if err != nil {
			t.Fatal(err)
		}
		var got [][2]string
		for _, c := range review.Doubts[0].Candidates() {
			got = append(got, [2]string{c.Value, c.ID})
		}
		want := [][2]string{{"Acme Energy · 1234 5678", "1234 5678"}, {"AE-20417", "AE-20417"}}
		if !slices.Equal(got, want) {
			t.Errorf("document %d offers %q, want %q", doc, got, want)
		}
	}
}

func TestTheIDADocumentAlreadyHoldsIsOfferedOnce(t *testing.T) {
	s := attrStore(t)
	run(t, s, "UPDATE documents SET sender_id = 10 WHERE id = 9")
	file(t, s, 9, typedID("5555 6666"))
	run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, '1111 2222 or 5555 6666', 'ai')")
	inReview(t, s, 9, `[{"field":"account","why":"two","value":"1111 2222","printed":"1111 2222","accounts":[{"ids":["1111 2222"]},{"ids":["5555 6666"]}]}]`)
	review, err := s.Review(context.Background(), filer, 9)
	if err != nil {
		t.Fatal(err)
	}
	var got [][2]string
	for _, c := range review.Doubts[0].Candidates() {
		got = append(got, [2]string{c.Value, c.Printed})
	}
	want := [][2]string{{"Acme Energy · 5555 6666", "5555 6666"}, {"1111 2222", "1111 2222"}}
	if !slices.Equal(got, want) {
		t.Errorf("offered %q, want %q", got, want)
	}
}

func TestAnIDThatBecameKnownSinceFilingIsOfferedAsItsAccount(t *testing.T) {
	s := attrStore(t)
	run(t, s, "INSERT INTO senders (id, name) VALUES (12, 'Umbrella Bank')")
	run(t, s, "UPDATE documents SET sender_id = 12 WHERE id = 6")
	run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, '1111 2222 or AE-20417', 'ai')")
	inReview(t, s, 9, `[{"field":"account","why":"two","accounts":[{"ids":["1111 2222"]},{"ids":["AE-20417"]}]}]`)
	// Document 6 is out of alex's reach.
	file(t, s, 6, typedID("AE-20417"))
	for _, tc := range []struct {
		p    authz.Principal
		want []string
	}{
		{filer, []string{"1111 2222", "Umbrella Bank · AE-20417"}},
		{alex, []string{"1111 2222", "AE-20417"}},
	} {
		review, err := s.Review(context.Background(), tc.p, 9)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range review.Doubts[0].Candidates() {
			got = append(got, c.Value)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("collections %v are offered %q, want %q", tc.p.Collections, got, tc.want)
		}
	}
}

func TestAnAccountsDocumentWithoutItsIDShowsNone(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	// The account's own name is an ID of a hidden document; alex sees another on 9.
	file(t, s, 6, set("account", api.AttributeChange{IDs: []string{"9988 7766", "AE-20417"}}))
	do(t, s, 9, typedID("AE-20417"))
	run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (3, ?, ?, 1, '')",
		attributeID(t, s, "account"), accountValue(t, s, "AE-20417"))
	inReview(t, s, 3, `[{"field":"account","why":"two"}]`)

	for _, p := range []authz.Principal{alex, filer} {
		got, err := s.Get(ctx, p, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range got.Attributes {
			if v.Account != nil && v.Account.ID != "" {
				t.Errorf("user %d is shown %q on the document", p.UserID, v.Account.ID)
			}
		}
		review, err := s.Review(ctx, p, 3)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal([]any{got.History, review})
		if err != nil {
			t.Fatal(err)
		}
		for _, hidden := range []string{"9988", "AE-20417"} {
			if strings.Contains(string(b), hidden) {
				t.Errorf("user %d is shown %q in %s", p.UserID, hidden, b)
			}
		}
	}
}

func TestADoubtedAmountKeepsItsThreeDecimals(t *testing.T) {
	s := attrStore(t)
	for figure, want := range map[string]string{"12.345": "KWD 12.345", "1.234": "KWD 1.234", "0.125": "KWD 0.125", "1234.567": "KWD 1,234.567"} {
		run(t, s, "DELETE FROM document_details WHERE document_id = 9")
		file(t, s, 9, set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: figure, Currency: "KWD"}}))
		inReview(t, s, 9, `[{"field":"amount","why":"two"}]`)
		review, err := s.Review(context.Background(), filer, 9)
		if err != nil {
			t.Fatal(err)
		}
		if got := review.Doubts[0].Guess; got == nil || got.Value != want {
			t.Errorf("%s is offered as %+v, want %q", figure, got, want)
		}
	}
}

func TestAnAmountTypedWithoutACurrencyIsReadInTheDocumentsOwn(t *testing.T) {
	s := attrStore(t)
	for _, c := range []api.AmountValue{{Figure: "5", Currency: "KWD"}, {Figure: "12.345"}} {
		file(t, s, 9, set("amount", api.AttributeChange{Amount: &c}))
	}
	if got := one[int64](t, s, "SELECT amount FROM document_details WHERE document_id = 9"); got != 12345 {
		t.Errorf("12.345 is kept as %d thousandths", got)
	}
}

func TestAnAccountIsNamedByTheSenderMostOfItsDocumentsHave(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	run(t, s, "UPDATE documents SET sender_id = 11 WHERE id = 3")
	file(t, s, 3, typedID("1234 5678"))
	do(t, s, 1, typedID("1234 5678"))
	file(t, s, 2, set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}}))
	do(t, s, 4, typedID("AE-20417"))
	do(t, s, 5, typedID("AE-20417"))
	do(t, s, 9, typedID("AE-20417"))
	a, _ := loadSet(t, s).ByKey("account")
	check := func(of, own string) {
		t.Helper()
		got, err := s.Accounts(ctx, filer, a)
		if err != nil || len(got) != 1 {
			t.Fatal(got, err)
		}
		// Three documents each: the ID of the older ones stands for it.
		if got[0].Of != of || got[0].Own != own || got[0].Count != 6 || !slices.Equal(got[0].IDs, []string{"1234 5678", "AE-20417"}) {
			t.Errorf("account = %+v, want of %q, own %q", got[0], of, own)
		}
	}
	check("Acme Energy", "")
	run(t, s, "UPDATE senders SET name = 'Globex Water' WHERE id = 10")
	check("Globex Water", "")
	run(t, s, "UPDATE attribute_values SET own_name = 'Flat'")
	run(t, s, "UPDATE attributes SET enabled = 0 WHERE key = 'sender'")
	check("", "Flat")

	// One more document makes the other ID the one that stands for it.
	run(t, s, "UPDATE documents SET status = 'ready' WHERE id = 9")
	run(t, s, "UPDATE documents SET trashed_at = 1 WHERE id = 3")
	got, err := s.Accounts(ctx, filer, a)
	if err != nil || got[0].IDs[0] != "AE-20417" || got[0].Count != 5 {
		t.Errorf("account = %+v, %v", got, err)
	}
}

func TestADocumentRowsAndFiltersCarryTheAttributesThatAreOn(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	day, number := "2027-01-31", "INV-1"
	do(t, s, 1, api.PatchRequest{Note: str("keep"), AddPeople: names("Alex"), Type: &api.SetRef{Name: "Bill"},
		Attributes: map[string]api.AttributeChange{
			"account": {ID: str("1234 5678")}, "about": {Ref: &api.SetRef{Name: "Car"}},
			"amount": {Amount: &api.AmountValue{Figure: "£1,320.80"}}, "due": {Date: &day}, "number": {Text: &number},
			"a100": {Add: names("Chess club", "Choir")},
		}})
	do(t, s, 2, typedID("1234 5678"))

	got := document(t, s, 1)
	keys := []string{}
	for _, v := range got.Attributes {
		keys = append(keys, v.Key)
	}
	if want := []string{"account", "amount", "due", "about", "number", "a100"}; !slices.Equal(keys, want) {
		t.Fatalf("attributes %v, want %v", keys, want)
	}
	if a := got.Attributes[0].Account; a.Of != "Acme Energy" || a.ID != "1234 5678" {
		t.Errorf("account %+v", a)
	}
	if a := got.Attributes[1].Amount; *a != (api.AmountValue{Figure: "1320.80", Currency: "GBP"}) {
		t.Errorf("amount %+v", a)
	}
	if got.Attributes[2].Date != day || got.Attributes[4].Text != number || got.Attributes[5].Refs[1].Name != "Choir" {
		t.Errorf("attributes %+v", got.Attributes)
	}
	// Documents 1 and 2 share Acme Energy and the account; document 8 is in the Trash.
	if want := map[string]int{"sender": 2, "type": 1, "account": 2, "about": 1}; !reflect.DeepEqual(got.SeeAll, want) {
		t.Errorf("see all %v, want %v", got.SeeAll, want)
	}
	if got.Own == nil || got.Own.Key != "amount" {
		t.Errorf("own %+v", got.Own)
	}

	facets, err := s.Facets(ctx, filer, query.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]api.AttributeFacet{}
	for _, f := range facets.Attributes {
		byKey[f.Key] = f
	}
	if v := byKey["account"].Values; len(v) != 1 || v[0].Name != "Acme Energy · 1234 5678" || v[0].Count != 2 || v[0].ID != "1234 5678" {
		t.Errorf("account facet %+v", v)
	}
	if byKey["amount"].Currency != "GBP" || !byKey["due"].Any || len(byKey["a100"].Values) != 2 {
		t.Errorf("facets %+v", byKey)
	}
	if _, ok := byKey["number"]; ok {
		t.Error("free text has a filter")
	}

	run(t, s, "UPDATE attributes SET enabled = 0")
	got = document(t, s, 1)
	if got.Sender != nil || got.Type != nil || len(got.People) != 0 || len(got.Tags) != 0 || got.Note != "" ||
		got.Attributes != nil || got.SeeAll != nil || got.Own != nil {
		t.Errorf("with everything off: %+v", got)
	}
	facets, err = s.Facets(ctx, filer, query.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(facets.Sender)+len(facets.Type)+len(facets.Person)+len(facets.Tag) != 0 || facets.Attributes != nil {
		t.Errorf("with everything off: %+v", facets)
	}
	bin, err := s.Trash(ctx, boss)
	if err != nil || len(bin.Documents) != 1 || bin.Documents[0].Sender != nil {
		t.Errorf("trash %+v, %v", bin.Documents, err)
	}
}

func TestHistoryWordsEveryKindByTheAttributesName(t *testing.T) {
	due, later := "2027-01-31", "2027-02-28"
	for key, c := range map[string]struct {
		changes []api.PatchRequest
		rename  string
		want    []string // oldest first
	}{
		"one name": {[]api.PatchRequest{set("about", api.AttributeChange{Ref: &api.SetRef{Name: "Car"}}),
			set("about", api.AttributeChange{Ref: &api.SetRef{Name: "Boiler"}}), set("about", api.AttributeChange{Clear: true})}, "",
			[]string{"Set About to Car", "Changed About from Car to Boiler", "Cleared About (was Boiler)"}},
		"several": {[]api.PatchRequest{set("a100", api.AttributeChange{Add: names("Chess club")}),
			set("a100", api.AttributeChange{Refs: names("Choir")}), set("a100", api.AttributeChange{Clear: true})}, "",
			[]string{"Added Chess club to Clubs", "Added Choir to Clubs, removed Chess club from Clubs", "Removed Choir from Clubs"}},
		"account": {[]api.PatchRequest{typedID("1234 5678"), typedID("AE-20417"), set("account", api.AttributeChange{Clear: true})}, "",
			[]string{"Set Account to 1234 5678", "Changed Account from 1234 5678 to AE-20417", "Cleared Account (was AE-20417)"}},
		"a second ID": {[]api.PatchRequest{typedID("1234 5678"), set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}})}, "",
			[]string{"Set Account to 1234 5678", "Added AE-20417 to Account"}},
		"text": {[]api.PatchRequest{set("number", api.AttributeChange{Text: str("INV-1")}),
			set("number", api.AttributeChange{Text: str("INV-2")}), set("number", api.AttributeChange{Clear: true})}, "",
			[]string{"Set Number to INV-1", "Changed Number from INV-1 to INV-2", "Cleared Number (was INV-2)"}},
		"date": {[]api.PatchRequest{set("due", api.AttributeChange{Date: &due}), set("due", api.AttributeChange{Date: &later}),
			set("due", api.AttributeChange{Clear: true})}, "",
			[]string{"Set Due to 31 Jan 2027", "Changed Due from 31 Jan 2027 to 28 Feb 2027", "Cleared Due (was 28 Feb 2027)"}},
		"amount": {[]api.PatchRequest{set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "£132.08"}}),
			set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "20", Currency: "CHF"}}),
			set("amount", api.AttributeChange{Clear: true})}, "",
			[]string{"Set Amount to £132.08", "Changed Amount from £132.08 to CHF 20.00", "Cleared Amount (was CHF 20.00)"}},
		"tags as they come": {[]api.PatchRequest{{AddTags: names("Home")}}, "", []string{"Added tag Home"}},
		"tags renamed":      {[]api.PatchRequest{{AddTags: names("Home")}}, "Labels", []string{"Added Home to Labels"}},
		"people renamed":    {[]api.PatchRequest{{AddPeople: names("Alex")}}, "Household", []string{"Added Alex to Household"}},
		"sender renamed":    {[]api.PatchRequest{{Sender: &api.SetRef{Name: "Globex Water"}}}, "From", []string{"Changed From from Acme Energy to Globex Water"}},
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			run(t, s, "DELETE FROM history")
			for _, change := range c.changes {
				do(t, s, 1, change)
			}
			if c.rename != "" {
				run(t, s, "UPDATE attributes SET name = ? WHERE key = ?", c.rename,
					map[string]string{"tags renamed": "tag", "people renamed": "person", "sender renamed": "sender"}[key])
			}
			got := historyOf(t, s, filer, 1)
			slices.Reverse(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("history %q, want %q", got, c.want)
			}
		})
	}
}

func TestAnAttributeThatIsOffLeavesHistoryAndReviewUntilItIsOnAgain(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	do(t, s, 1, set("about", api.AttributeChange{Ref: &api.SetRef{Name: "Car"}}))
	inReview(t, s, 2, `[{"field":"about","why":"two things","value":"Boiler","others":[{"value":"Flat"}]},{"field":"date","why":"two dates"}]`)
	asked := func() []string {
		t.Helper()
		got, err := s.Review(ctx, filer, 2)
		if err != nil {
			t.Fatal(err)
		}
		fields := []string{}
		for _, d := range got.Doubts {
			fields = append(fields, d.Field)
		}
		return fields
	}
	words := len(historyOf(t, s, filer, 1))
	run(t, s, "UPDATE attributes SET enabled = 0 WHERE key = 'about'")
	if got := historyOf(t, s, filer, 1); len(got) != words-1 || slices.Contains(got, "Set About to Car") {
		t.Errorf("history while off: %q", got)
	}
	if got := asked(); !slices.Equal(got, []string{"date"}) {
		t.Errorf("asked while off: %v", got)
	}
	run(t, s, "UPDATE attributes SET enabled = 1 WHERE key = 'about'")
	review, err := s.Review(ctx, filer, 2)
	if err != nil {
		t.Fatal(err)
	}
	if d := review.Doubts[0]; d.Guess == nil || d.Guess.Value != "Boiler" || len(d.Others) != 1 || d.Others[0].Value != "Flat" {
		t.Errorf("asked %+v %+v", d.Guess, d.Others)
	}
}

func TestAQuestionHeldWithItsAttributeOffShowsAgain(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	doubts := `[{"field":"about","why":"two things","value":"Car"}]`
	run(t, s, "INSERT INTO held_questions (document_id, step, reason, doubts, doubt, held_at) VALUES (2, 'retry', 'two things', ?, 1, 1)", doubts)
	// Put back as turning the attribute on does, the flag on its own since the trigger clears it.
	run(t, s, `UPDATE documents SET status = 'needs_look', step = h.step, reason = h.reason, doubts = h.doubts
		FROM held_questions h WHERE h.document_id = documents.id`)
	run(t, s, "UPDATE documents SET doubt = 1 WHERE id = 2")
	got, err := s.Review(ctx, filer, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cause != "doubt" || len(got.Doubts) != 1 || got.Doubts[0].Field != "about" || got.Doubts[0].Guess.Value != "Car" {
		t.Errorf("review %+v", got)
	}
}

func TestPlacesGivesThePageThatPrintsEachID(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	do(t, s, 1, typedID("1234 5678"))
	run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (1, 2, 'Account 1234-5678 closed', 'layer')")
	got, err := s.Places(ctx, alex, 1)
	if want := []Place{{Key: "account", Page: 2, Printed: "1234-5678"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("places %+v, %v", got, err)
	}
	if _, err := s.Places(ctx, alex, 6); err == nil {
		t.Error("places of a hidden document")
	}
}

// prepared counts the statements sent to the database.
type prepared struct {
	driver.Conn
	n *atomic.Int64
}

func (c prepared) Prepare(q string) (driver.Stmt, error) {
	c.n.Add(1)
	return c.Conn.Prepare(q)
}

type counter struct {
	open func() (driver.Conn, error)
}

func (c counter) Connect(context.Context) (driver.Conn, error) { return c.open() }
func (c counter) Driver() driver.Driver                        { return nil }

func TestAListTakesAsManyQueriesForSixtyRowsAsForThree(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	run(t, s, "UPDATE attributes SET on_rows = 0")
	run(t, s, "UPDATE attributes SET on_rows = 1 WHERE key = 'account'")
	account := attributeID(t, s, "account")
	for i := range 60 {
		doc := 100 + i
		run(t, s, `INSERT INTO documents (id, collection_id, owner_id, title, status, sha256, source, created_at, updated_at)
			VALUES (?, 1, 1, 'x', 'ready', ?, 'upload', ?, 1)`, doc, strings.Repeat("0", 64), 2000+i)
		run(t, s, "INSERT INTO attribute_values (id, attribute_id, name) VALUES (?, ?, ?)", doc, account, fmt.Sprintf("AE-%d", doc))
		run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (?, ?, ?, 1, ?)",
			doc, account, doc, fmt.Sprintf("AE-%d", doc))
	}
	var path string
	var seq, name string
	if err := s.db.R.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	var n atomic.Int64
	drv := s.db.R.Driver()
	real := s.db.R
	s.db.R = sql.OpenDB(counter{func() (driver.Conn, error) {
		c, err := drv.Open("file:" + path)
		return prepared{c, &n}, err
	}})
	t.Cleanup(func() { _ = s.db.R.Close(); s.db.R = real })
	queries := func(limit int) int64 {
		t.Helper()
		n.Store(0)
		got, err := s.List(ctx, filer, query.Filter{}, query.SortAdded, "", limit)
		if err != nil || len(got.Documents) != limit || got.Documents[1].Own == nil {
			t.Fatal(len(got.Documents), err)
		}
		return n.Load()
	}
	if few, many := queries(3), queries(60); few != many || few == 0 {
		t.Errorf("%d queries for 3 rows, %d for 60", few, many)
	}
}

func TestTwoPrintedIDsOfDifferentAccountsAreSaidToBeApart(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	file(t, s, 6, typedID("AE-20417"))
	file(t, s, 1, typedID("GX-55501"))
	run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'AE-20417 GX-55501 AE-30001 GX-30002', 'ai')")
	// The filing knew none of them: what is known now is what a save would meet.
	for _, tc := range []struct {
		name, first, second string
		p                   authz.Principal
		apart               bool
	}{
		{"two known accounts", "AE-20417", "GX-55501", filer, true},
		{"one known and one new", "AE-20417", "GX-30002", filer, false},
		{"two new", "AE-30001", "GX-30002", filer, false},
		{"a reader who could not save", "AE-20417", "GX-55501", authz.Principal{UserID: 1, AllCollections: true, Perms: authz.View}, false},
	} {
		inReview(t, s, 9, fmt.Sprintf(`[{"field":"account","why":"unsure","value":%q,"printed":%[1]q,"others":[{"value":%q}],"accounts":[{"ids":[%[1]q]},{"ids":[%[2]q]}]}]`, tc.first, tc.second))
		review, err := s.Review(ctx, tc.p, 9)
		if err != nil {
			t.Fatal(err)
		}
		if got := review.Doubts[0].Apart; got != tc.apart {
			t.Errorf("%s: apart = %v", tc.name, got)
		}
	}
}

func TestAnAmountIsOnARowOnlyWhereItIsFilledIn(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	do(t, s, 1, set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "£132.08"}}))
	// Another attribute is the one shown on rows.
	run(t, s, "UPDATE attributes SET on_rows = (key = 'due')")
	amounts := func() map[int64]*api.AmountValue {
		t.Helper()
		r, err := s.List(ctx, filer, query.Filter{}, "", "", 50)
		if err != nil {
			t.Fatal(err)
		}
		out := map[int64]*api.AmountValue{}
		for _, d := range r.Documents {
			if d.Amount != nil {
				out[d.ID] = d.Amount
			}
		}
		return out
	}
	want := map[int64]*api.AmountValue{1: {Figure: "132.08", Currency: "GBP"}}
	if got := amounts(); !reflect.DeepEqual(got, want) {
		t.Errorf("amounts %+v", got)
	}
	run(t, s, "UPDATE attributes SET enabled = 0 WHERE key = 'amount'")
	if got := amounts(); len(got) != 0 {
		t.Errorf("amounts with the attribute off: %+v", got)
	}
}
