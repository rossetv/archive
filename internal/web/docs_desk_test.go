package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// paper is one made-up document of a sender (0 for none) and type, in Alex's
// collection or Sam's.
func (e *docsEnv) paper(t *testing.T, owner, col int64, title, date string, sender, typ int64) int64 {
	t.Helper()
	id := e.addDoc(t, owner, col, title, "application/pdf", strings.Repeat("d", 64))
	e.exec(t, `UPDATE documents SET doc_date = NULLIF(?, ''), sender_id = NULLIF(?, 0), type_id = NULLIF(?, 0), created_at = ? WHERE id = ?`,
		date, sender, typ, id, id)
	return id
}

func newDeskEnv(t *testing.T) *docsEnv {
	t.Helper()
	e := newDocsEnv(t)
	// The fixture's own two papers would be in every answer.
	e.exec(t, `UPDATE documents SET trashed_at = 1`)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (50, 'Acme Energy'), (51, 'Aqua Water')`)
	e.exec(t, `INSERT INTO types (id, name) VALUES (60, 'Bill'), (61, 'Letter')`)
	return e
}

func deskAnswer[T any](t *testing.T, e *docsEnv, user int64, path string) T {
	t.Helper()
	rec := e.call(user, "GET", path, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	return decodeInto[T](t, rec)
}

func sortedIDs(rows []api.DocumentRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	slices.Sort(out)
	return out
}

func sorted(ids ...int64) []int64 {
	slices.Sort(ids)
	return ids
}

func TestPilesAreCountedOverWhatThePersonSees(t *testing.T) {
	e := newDeskEnv(t)
	sams := []int64{
		e.paper(t, e.Sam, e.SamCol, "Electricity bill April 2025", "2025-04-01", 50, 60),
		e.paper(t, e.Sam, e.SamCol, "Electricity bill May 2025", "2025-05-01", 50, 60),
	}
	for _, month := range []string{"January", "February", "March"} {
		e.paper(t, e.Alex, e.AlexCol, "Electricity bill "+month+" 2025", "2025-01-01", 50, 60)
	}

	sam := deskAnswer[api.PilesResponse](t, e, e.Sam, "/api/piles")
	if len(sam.Piles) != 0 || sam.Loose != 2 || !slices.Equal(sortedIDs(sam.OneOffs), sorted(sams...)) {
		t.Errorf("two of five alike: %+v", sam)
	}
	if list := deskAnswer[api.DocumentsResponse](t, e, e.Sam, "/api/documents?loose=1"); list.Total != 2 {
		t.Errorf("loose=1 lists %d", list.Total)
	}
	alex := deskAnswer[api.PilesResponse](t, e, e.Alex, "/api/piles")
	if len(alex.Piles) != 1 || alex.Piles[0].Count != 3 || alex.Piles[0].Key != "50.60.electricity bill" || alex.Loose != 0 {
		t.Errorf("Alex's three: %+v", alex)
	}
	if of := deskAnswer[api.PilesResponse](t, e, e.Sam, fmt.Sprintf("/api/piles?of=%d", sams[0])); len(of.Piles) != 0 {
		t.Errorf("of a paper in no pile: %+v", of)
	}
}

func TestDeskTellsNothingOfWhatIsOutOfSight(t *testing.T) {
	e := newDeskEnv(t)
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'due'`)
	due := func(doc int64, date string) {
		e.exec(t, `INSERT INTO document_details (document_id, attribute_id, text) SELECT ?, id, ? FROM attributes WHERE key = 'due'`, doc, date)
	}
	person := func(doc int64) {
		e.exec(t, `INSERT OR IGNORE INTO people (id, name) VALUES (70, 'Robin')`)
		e.exec(t, `INSERT INTO document_people (document_id, person_id) VALUES (?, 70)`, doc)
	}
	mine := e.paper(t, e.Sam, e.SamCol, "Water bill 2025", "2025-03-01", 51, 60)
	hidden := e.paper(t, e.Alex, e.AlexCol, "Secret boiler service 2025", "2025-04-01", 50, 60)
	// In Sam's collection, but not shared through it until the rules have run.
	waiting := e.paper(t, e.Alex, e.SamCol, "Secret awaiting letter", "2025-05-01", 50, 61)
	e.exec(t, `UPDATE documents SET awaiting_rules = 1 WHERE id = ?`, waiting)
	for _, id := range []int64{mine, hidden, waiting} {
		due(id, "2026-02-01")
		person(id)
	}

	desk := deskAnswer[api.DeskResponse](t, e, e.Sam, "/api/desk?today=2026-01-01")
	if desk.Total != 1 || desk.AddedWeek != 0 || desk.ComingTotal != 1 || len(desk.Coming) != 1 || desk.Coming[0].Document.ID != mine {
		t.Errorf("counts and dates: %+v", desk)
	}
	if !slices.Equal(sortedIDs(desk.Newest), []int64{mine}) {
		t.Errorf("newest: %v", sortedIDs(desk.Newest))
	}
	if len(desk.Folders) != 1 || desk.Folders[0].ID != e.SamCol || desk.Folders[0].Count != 1 || !slices.Equal(desk.Folders[0].Papers, []int64{mine}) {
		t.Errorf("folders: %+v", desk.Folders)
	}
	if len(desk.People) != 1 || desk.People[0].Count != 1 {
		t.Errorf("people: %+v", desk.People)
	}
	piles := deskAnswer[api.PilesResponse](t, e, e.Sam, "/api/piles")
	if len(piles.Piles) != 0 || piles.Loose != 1 || !slices.Equal(sortedIDs(piles.OneOffs), []int64{mine}) {
		t.Errorf("piles: %+v", piles)
	}
	for _, id := range []int64{hidden, waiting} {
		if rec := e.call(e.Sam, "GET", fmt.Sprintf("/api/piles?of=%d", id), nil); rec.Code != http.StatusNotFound {
			t.Errorf("of=%d: %d %s", id, rec.Code, rec.Body)
		}
	}
	arrivals := deskAnswer[api.ArrivalsResponse](t, e, e.Sam, "/api/arrivals")
	if !slices.Equal(sortedIDs(arrivals.Newest), []int64{mine}) {
		t.Errorf("arrivals' newest: %v", sortedIDs(arrivals.Newest))
	}
}

func TestDeskComingAndFolders(t *testing.T) {
	e := newDeskEnv(t)
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'due'`)
	e.exec(t, `INSERT INTO attributes (key, name, kind, enabled, position, made_at) VALUES ('a100', 'Appointment', 'date', 1, 100, 1)`)
	date := func(doc int64, key, on string) {
		e.exec(t, `INSERT INTO document_details (document_id, attribute_id, text) SELECT ?, id, ? FROM attributes WHERE key = ?`, doc, on, key)
	}
	first := e.paper(t, e.Alex, e.AlexCol, "Dentist letter March 2026", "2026-03-01", 0, 0)
	second := e.paper(t, e.Alex, e.AlexCol, "Car insurance renewal 2026", "2026-02-01", 0, 0)
	gone := e.paper(t, e.Alex, e.AlexCol, "Old notice", "", 0, 0)
	off := e.paper(t, e.Alex, e.AlexCol, "Passport", "", 0, 0)
	date(first, "a100", "2026-06-01")
	date(first, "due", "2026-08-01")
	date(second, "due", "2026-07-01")
	date(gone, "due", "2026-05-31")
	date(off, "expires", "2026-07-02")
	// The day before a year on is the last told of: a year on would be shown like today.
	date(off, "due", "2027-05-31")
	date(off, "a100", "2027-06-01")
	// A year from 29 February ends on 1 March.
	date(second, "a100", "2029-03-01")
	// A locked file has no first page to show.
	e.exec(t, `UPDATE documents SET status = 'needs_look', reason = 'Password protected', doc_date = '2027-01-01' WHERE id = ?`, gone)
	other := e.paper(t, e.Alex, e.SamCol, "Alex's own letter in a folder of Sam's", "", 0, 0)

	desk := deskAnswer[api.DeskResponse](t, e, e.Alex, "/api/desk?today=2026-06-01")
	var got []string
	for _, c := range desk.Coming {
		got = append(got, fmt.Sprintf("%s %s %d %s", c.Date, c.Name, c.Document.ID, c.Title))
	}
	want := []string{
		fmt.Sprintf("2026-06-01 Appointment %d Dentist letter", first),
		fmt.Sprintf("2026-07-01 Due %d Car insurance renewal", second),
		fmt.Sprintf("2026-08-01 Due %d Dentist letter", first),
		fmt.Sprintf("2027-05-31 Due %d Passport", off),
	}
	if !slices.Equal(got, want) || desk.ComingTotal != 4 {
		t.Errorf("coming %d:\n%s", desk.ComingTotal, strings.Join(got, "\n"))
	}
	leap := deskAnswer[api.DeskResponse](t, e, e.Alex, "/api/desk?today=2028-02-29")
	if leap.ComingTotal != 1 || len(leap.Coming) != 1 || leap.Coming[0].Date != "2029-03-01" {
		t.Errorf("from 29 February, coming %d: %+v", leap.ComingTotal, leap.Coming)
	}
	// Alex's own paper counts, but the folder it lies in is not one of theirs.
	if desk.Total != 5 || len(desk.Folders) != 1 || desk.Folders[0].Count != 4 ||
		!slices.Equal(desk.Folders[0].Papers, []int64{first, second, off}) {
		t.Errorf("total %d, folders %+v; own paper %d", desk.Total, desk.Folders, other)
	}
	for _, bad := range []string{"", "?today=", "?today=tomorrow", "?today=2026-13-01"} {
		if rec := e.call(e.Alex, "GET", "/api/desk"+bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("desk%s: %d", bad, rec.Code)
		}
	}
}

func TestDeskPutsTheDefaultFolderFirstAndThenTheFullest(t *testing.T) {
	e := newDeskEnv(t)
	e.exec(t, `INSERT INTO collections (id, name) VALUES (90, 'Allotment'), (91, 'Car')`)
	e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
	e.paper(t, e.Alex, 91, "Tyre receipt", "", 0, 0)
	e.paper(t, e.Alex, 91, "MOT certificate", "", 0, 0)
	e.paper(t, e.Alex, e.SamCol, "Gas safety record", "", 0, 0)

	desk := deskAnswer[api.DeskResponse](t, e, e.Alex, "/api/desk?today=2026-01-01")
	var ids []int64
	for _, f := range desk.Folders {
		ids = append(ids, f.ID)
		if f.Papers == nil {
			t.Errorf("%s has no list of papers", f.Name)
		}
	}
	if !slices.Equal(ids, []int64{e.AlexCol, 91, e.SamCol, 90}) {
		t.Errorf("folders in order %v", ids)
	}
}

func TestArrivalsNewestSeesWhatWasFiledSinceTheLastAsk(t *testing.T) {
	e := newDeskEnv(t)
	id := e.paper(t, e.Alex, e.AlexCol, "Council tax bill 2026", "", 0, 0)
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, id)
	if got := deskAnswer[api.ArrivalsResponse](t, e, e.Alex, "/api/arrivals"); len(got.Newest) != 0 {
		t.Fatalf("still being read: %v", sortedIDs(got.Newest))
	}
	e.exec(t, `UPDATE documents SET status = 'ready' WHERE id = ?`, id)
	if got := deskAnswer[api.ArrivalsResponse](t, e, e.Alex, "/api/arrivals"); !slices.Equal(sortedIDs(got.Newest), []int64{id}) {
		t.Errorf("filed: %v", sortedIDs(got.Newest))
	}
	if got := deskAnswer[api.ArrivalsResponse](t, e, e.Sam, "/api/arrivals"); len(got.Newest) != 0 {
		t.Errorf("a viewer of another folder: %v", sortedIDs(got.Newest))
	}
}

// every is what each way of reading the library says matches, by name.
func (e *docsEnv) every(t *testing.T, v url.Values) map[string]int {
	t.Helper()
	enc := v.Encode()
	out := map[string]int{
		"list":   deskAnswer[api.DocumentsResponse](t, e, e.Alex, "/api/documents?"+enc).Total,
		"ids":    deskAnswer[api.IDsResponse](t, e, e.Alex, "/api/documents/ids?"+enc).Total,
		"facets": deskAnswer[api.FacetsResponse](t, e, e.Alex, "/api/facets?"+enc).Total,
	}
	if v.Has("q") {
		best := url.Values{"sort": {"best"}}
		for k, x := range v {
			best[k] = x
		}
		out["best match"] = len(deskAnswer[api.DocumentsResponse](t, e, e.Alex, "/api/documents?"+best.Encode()).Documents)
		out["best ids"] = len(deskAnswer[api.IDsResponse](t, e, e.Alex, "/api/documents/ids?"+best.Encode()).IDs)
		f, err := query.Parse(v)
		if err != nil {
			t.Fatal(err)
		}
		p, err := e.Auth.PrincipalFor(context.Background(), e.Alex)
		if err != nil {
			t.Fatal(err)
		}
		if out["count"], err = search.Count(context.Background(), e.DB.R, p, f); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestEveryReadingAgreesOnPilesAndLoosePapers(t *testing.T) {
	e := newDeskEnv(t)
	// Best match follows the search's order, which the app plugs in.
	e.D.Store.Search = func(ctx context.Context, p authz.Principal, q string, f query.Filter) ([]int64, error) {
		f.Q = q
		return search.Rank(ctx, e.DB.R, p, f)
	}
	month := []string{"January", "February", "March"}
	for i, m := range month {
		date := fmt.Sprintf("2025-0%d-01", i+1)
		e.paper(t, e.Alex, e.AlexCol, "Electricity bill "+m+" 2025", date, 50, 60)
		e.paper(t, e.Alex, e.AlexCol, "Water bill Nr. 5 "+m+" 2025", date, 51, 60)
	}
	e.paper(t, e.Alex, e.AlexCol, "Electricity bill April 2024", "2024-04-01", 50, 60)
	e.paper(t, e.Alex, e.AlexCol, "Meter bill", "2025-01-01", 50, 60)
	// Without a sender or a type a paper is loose, alike or not.
	for range 3 {
		e.paper(t, e.Alex, e.AlexCol, "Loose bill", "2025-01-01", 0, 60)
		e.paper(t, e.Alex, e.AlexCol, "Typeless bill", "2025-01-01", 50, 0)
	}

	agree := func(filter string, want int) {
		t.Helper()
		for _, q := range []string{"", "bill"} {
			v, err := url.ParseQuery(filter)
			if err != nil {
				t.Fatal(err)
			}
			if q != "" {
				v.Set("q", q)
			}
			for how, n := range e.every(t, v) {
				if n != want {
					t.Errorf("%s q=%q: %s says %d, want %d", filter, q, how, n, want)
				}
			}
		}
	}
	agree("loose=1", 7)
	agree("pile="+url.QueryEscape("50.60.electricity bill"), 4)
	// A stem with dots, and a key made from a title as it was.
	agree("pile="+url.QueryEscape("51.60.water bill nr. 5"), 3)
	agree("pile="+url.QueryEscape("51.60.Water bill Nr. 5 March 2025"), 3)
	agree("pile="+url.QueryEscape("50.60.electricity bill")+"&pile="+url.QueryEscape("51.60.water bill nr. 5"), 7)
	agree("pile="+url.QueryEscape("50.61.electricity bill"), 0)

	for filter, want := range map[string]struct{ total, loose, piles int }{
		"":          {14, 7, 2},
		"year=2025": {13, 7, 2},
		"year=2024": {1, 1, 0},
	} {
		got := deskAnswer[api.PilesResponse](t, e, e.Alex, "/api/piles?"+filter)
		sum := got.Loose
		for _, p := range got.Piles {
			sum += p.Count
		}
		list := deskAnswer[api.DocumentsResponse](t, e, e.Alex, "/api/documents?"+filter)
		loose := deskAnswer[api.DocumentsResponse](t, e, e.Alex, "/api/documents?loose=1&"+filter)
		if sum != want.total || list.Total != want.total || got.Loose != want.loose || loose.Total != want.loose || len(got.Piles) != want.piles {
			t.Errorf("%q: loose %d, piles %+v, list %d, loose=1 %d", filter, got.Loose, got.Piles, list.Total, loose.Total)
		}
	}
	// The only paper of its pile in a year lies among the one-offs, not in a pile of one.
	agree("loose=1&year=2024", 1)
	one := deskAnswer[api.PilesResponse](t, e, e.Alex, "/api/piles?year=2024")
	if len(one.Piles) != 0 || len(one.OneOffs) != 1 || one.Loose != 1 {
		t.Errorf("alone in its year: %+v", one)
	}
	newest := deskAnswer[api.PilesResponse](t, e, e.Alex, "/api/piles")
	if len(newest.OneOffs) != 7 || newest.Piles[0].Latest != "2025-03-01" || newest.Piles[0].Name == "" || len(newest.Piles[0].Papers) != 3 ||
		newest.Piles[0].Sender.Name == "" || newest.Piles[0].Type.Name != "Bill" {
		t.Errorf("piles: %+v", newest)
	}
	for range 2 {
		e.paper(t, e.Alex, e.AlexCol, "Stray note", "2020-01-01", 0, 0)
	}
	if got := deskAnswer[api.PilesResponse](t, e, e.Alex, "/api/piles"); len(got.OneOffs) != 8 || got.Loose != 9 {
		t.Errorf("a full fan: %d rows, %d loose", len(got.OneOffs), got.Loose)
	}
}

// Each sees one paper of a pile from 2024 and a hidden one lies beside it, which
// must not make the one they see anything but alone. Nor do Alex's make a pile of
// Sam's two water bills.
func TestAPaperAloneOfItsPileIsLooseForWhoeverSeesNoOther(t *testing.T) {
	e := newDeskEnv(t)
	bill := func(user, col int64, title, date string) int64 {
		return e.paper(t, user, col, title, date, 50, 60)
	}
	sams := []int64{
		bill(e.Sam, e.SamCol, "Electricity bill April 2024", "2024-04-01"),
		bill(e.Sam, e.SamCol, "Water bill April 2024", "2024-04-01"),
		bill(e.Sam, e.SamCol, "Water bill May 2024", "2024-05-01"),
	}
	alexs := []int64{
		bill(e.Alex, e.AlexCol, "Electricity bill June 2024", "2024-06-01"),
		bill(e.Alex, e.AlexCol, "Water bill June 2024", "2024-06-01"),
	}
	for _, month := range []string{"April", "May"} {
		bill(e.Sam, e.SamCol, "Electricity bill "+month+" 2025", "2025-04-01")
		bill(e.Alex, e.AlexCol, "Electricity bill "+month+" 2025", "2025-04-01")
	}

	for user, want := range map[int64][]int64{e.Sam: sorted(sams...), e.Alex: sorted(alexs...)} {
		list := deskAnswer[api.DocumentsResponse](t, e, user, "/api/documents?loose=1&year=2024")
		ids := deskAnswer[api.IDsResponse](t, e, user, "/api/documents/ids?loose=1&year=2024")
		facets := deskAnswer[api.FacetsResponse](t, e, user, "/api/facets?loose=1&year=2024")
		piles := deskAnswer[api.PilesResponse](t, e, user, "/api/piles?year=2024")
		if !slices.Equal(sortedIDs(list.Documents), want) || !slices.Equal(sorted(ids.IDs...), want) || facets.Total != len(want) ||
			piles.Loose != len(want) || !slices.Equal(sortedIDs(piles.OneOffs), want) || len(piles.Piles) != 0 {
			t.Errorf("user %d: list %v, ids %v, facets %d, piles %+v", user, sortedIDs(list.Documents), ids.IDs, facets.Total, piles)
		}
		// The two of 2025 lie together, so that year has no one-off.
		if len(facets.Year) != 1 || facets.Year[0].Value != "2024" || facets.Year[0].Count != len(want) {
			t.Errorf("user %d: years %+v", user, facets.Year)
		}
	}
}

func TestPilesGoWithSendersAndTypes(t *testing.T) {
	for _, off := range []string{"sender", "type"} {
		t.Run(off, func(t *testing.T) {
			t.Parallel()
			e := newDeskEnv(t)
			var id int64
			for range 3 {
				id = e.paper(t, e.Alex, e.AlexCol, "Water bill", "", 51, 60)
			}
			e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key = ?`, off)
			for filter, want := range map[string]int{"pile=51.60.water+bill": 0, "loose=1": 3} {
				list := deskAnswer[api.DocumentsResponse](t, e, e.Alex, "/api/documents?"+filter)
				facets := deskAnswer[api.FacetsResponse](t, e, e.Alex, "/api/facets?"+filter)
				if list.Total != want || facets.Total != want {
					t.Errorf("%s: list %d, facets %d, want %d", filter, list.Total, facets.Total, want)
				}
			}
			for _, path := range []string{"/api/piles", "/api/piles?of=" + strconv.FormatInt(id, 10)} {
				if got := deskAnswer[api.PilesResponse](t, e, e.Alex, path); len(got.Piles) != 0 {
					t.Errorf("%s: %+v", path, got.Piles)
				}
			}
		})
	}
}

func TestPilesOfOnePaperAndKeysThatAreNonsense(t *testing.T) {
	e := newDeskEnv(t)
	var ids []int64
	for _, m := range []string{"January", "February", "March"} {
		ids = append(ids, e.paper(t, e.Alex, e.AlexCol, "Water bill "+m, "2025-01-01", 51, 60))
	}
	for range 3 {
		e.paper(t, e.Alex, e.AlexCol, "Water bill 2024", "2024-01-01", 50, 60)
	}
	of := deskAnswer[api.PilesResponse](t, e, e.Alex, fmt.Sprintf("/api/piles?of=%d&year=1999", ids[0]))
	if len(of.Piles) != 1 || of.Piles[0].Key != "51.60.water bill" || of.Piles[0].Count != 3 || len(of.OneOffs) != 0 || of.Loose != 0 {
		t.Errorf("of: %+v", of)
	}
	e.trashDoc(t, ids[2])
	if of := deskAnswer[api.PilesResponse](t, e, e.Alex, fmt.Sprintf("/api/piles?of=%d", ids[2])); len(of.Piles) != 0 {
		t.Errorf("of a trashed paper: %+v", of)
	}
	for _, bad := range []string{"pile=x", "pile=1.2", "pile=1.2.", "pile=0.2.bill", "pile=1.b.bill", "loose=2", "of=x", "of=-1"} {
		if rec := e.call(e.Alex, "GET", "/api/piles?"+bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
}
