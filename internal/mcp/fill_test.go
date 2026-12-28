package mcp

import (
	"cmp"
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/reprocess"
)

const pricedModel = "claude-haiku-5-5"

// fakeFiler sizes and chooses the documents that hold nothing of an attribute,
// as filing does, and asks no AI. Every other method is left unimplemented.
type fakeFiler struct {
	reprocess.Filer
	db    *db.DB
	model string
	// perDocument is the bytes a document would send, 330,000 if 0. From the
	// sizing numbered dearerFrom on, it is ten times that.
	perDocument       int64
	sized, dearerFrom int
}

func (f *fakeFiler) Ready(context.Context) (ai.Provider, string, bool, error) {
	return ai.Anthropic, f.model, true, nil
}

const lacking = `FROM documents d JOIN attributes a ON a.id = ? WHERE d.trashed_at IS NULL
	AND (a.everywhere OR d.collection_id IN (SELECT collection_id FROM attribute_collections c WHERE c.attribute_id = a.id))
	AND d.id NOT IN (SELECT document_id FROM document_values v WHERE v.attribute_id = a.id)`

func (f *fakeFiler) Size(ctx context.Context, p authz.Principal, s reprocess.Subject, _ reprocess.Scope) (reprocess.Size, error) {
	var out reprocess.Size
	var id int64
	if err := f.db.R.QueryRowContext(ctx, `SELECT id FROM attributes WHERE key = ?`, s.Key).Scan(&id); err != nil {
		return out, err
	}
	seen, args := authz.Visible(p, "d", authz.Live)
	err := f.db.R.QueryRowContext(ctx, "SELECT count(*), count(*) FILTER (WHERE "+seen+") "+lacking, append(args, id)...). //nolint:gosec // fixed text and the scope
																Scan(&out.Documents, &out.Seen)
	out.Bytes = int64(out.Documents) * cmp.Or(f.perDocument, 330_000)
	if f.sized++; f.dearerFrom != 0 && f.sized >= f.dearerFrom {
		out.Bytes *= 10
	}
	return out, err
}

func (f *fakeFiler) Choose(ctx context.Context, tx *sql.Tx, run reprocess.Run) (int, error) {
	res, err := tx.ExecContext(ctx, "INSERT INTO reprocess_documents (run_id, document_id) SELECT ?, d.id "+lacking, run.ID, run.AttributeID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// flat makes a text attribute that no document holds anything of.
func (f *fixture) flat(t *testing.T) attrchange.Attribute {
	t.Helper()
	a, err := f.Deps.Attributes.Add(context.Background(), byPerson(f.Alex), attrchange.New{Name: "Flat", Kind: attributes.Text, Rule: "The flat."})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// queued is how many documents the runs started would go through.
func (f *fixture) queued(t *testing.T) int {
	t.Helper()
	return f.count(t, `SELECT COUNT(*) FROM reprocess_documents`)
}

func TestOlderDocumentsAreFilledInOnlyOnAYesToTheCost(t *testing.T) {
	f := owner(t)
	f.flat(t)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	args := m{"attribute": "Flat"}
	if text, isErr := call(t, cs, "fill_attribute", args); !isErr || f.queued(t) != 0 {
		t.Fatalf("after a no: %s", text)
	}
	cost := regexp.MustCompile(`About \$\d+\.\d\d on your own AI key\. This is an estimate, at the provider’s half price, which can take up to two days\.`)
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "‘Flat’") || !strings.Contains(who.asked[0], "the 2 documents without it") || !cost.MatchString(who.asked[0]) {
		t.Fatalf("asked %q", who.asked)
	}
	who.action = "accept"
	out := ok[filledOut](t, cs, "fill_attribute", args)
	if f.queued(t) != 2 || out.Documents != 2 || !strings.Contains(out.Message, "goes on by itself") {
		t.Fatalf("queued %d: %+v", f.queued(t), out)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM reprocess_runs WHERE way = 'fill' AND via_claude = 1 AND state = 'running'`); n != 1 {
		t.Errorf("%d runs", n)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM security_log WHERE kind = 'setting_changed' AND detail ->> 'setting' = 'reprocess'
		AND detail ->> 'action' = 'started' AND detail ->> 'name' = 'Flat' AND detail ->> 'figure' LIKE 'about $%' AND detail ->> 'actor' = 'Claude'`); n != 1 {
		t.Errorf("logged %d times", n)
	}
}

func TestAYesIsAskedForAnUnknownCostAndForNoCost(t *testing.T) {
	f := owner(t)
	f.flat(t)
	f.Deps.Reprocess.Filer.(*fakeFiler).model = "mystery-model"
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	call(t, cs, "fill_attribute", m{"attribute": "Flat"})
	want := "Cost not known: Archive has no price for the model you use. It would send about 200,000 tokens on your own AI key, and can take up to two days."
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], want) || strings.Contains(who.asked[0], "$") {
		t.Errorf("unknown: %q", who.asked)
	}
	f.insert(t, `UPDATE attributes SET enabled = 1 WHERE key = 'origin'`)
	call(t, cs, "fill_attribute", m{"attribute": "Origin"})
	if len(who.asked) != 2 || !strings.Contains(who.asked[1], "This costs nothing.") || strings.Contains(who.asked[1], "AI key") {
		t.Errorf("free: %q", who.asked)
	}
	if f.queued(t) != 0 {
		t.Errorf("queued %d after two noes", f.queued(t))
	}
}

func TestAYesToAFillIsNotGoodForMoreDocumentsOrWithoutTheRight(t *testing.T) {
	f := owner(t)
	f.flat(t)
	by := f.Deps.Verifier.(tokenVerifier).by
	cs := dial(t, f.serve(t), "alex-token", byHand())
	args := m{"attribute": "Flat"}
	state := send(t, cs, "fill_attribute", args, "", "").RequestState
	f.docs(t, 1, f.AlexCol)
	again := send(t, cs, "fill_attribute", args, state, "accept")
	if again.RequestState == "" || f.queued(t) != 0 {
		t.Fatalf("more documents than were read out: %+v", again.Content)
	}
	less := f.Alex
	less.Perms &^= authz.ManageSettings
	by["alex-token"] = less
	if res := send(t, cs, "fill_attribute", args, again.RequestState, "accept"); !res.IsError || f.queued(t) != 0 {
		t.Fatalf("without the right: %+v", res.Content)
	}
}

func TestNoFillIsOfferedWhereThereIsNoneToStart(t *testing.T) {
	f := owner(t)
	club := f.club(t, "Club", "Chess", f.AlexDoc, f.SamDoc)
	f.flat(t)
	who := &person{action: "accept"}
	srv := f.serve(t)
	cs := dial(t, srv, "alex-token", who.options())
	if out := ok[filledOut](t, cs, "fill_attribute", m{"attribute": club.Key}); !strings.Contains(out.Message, "No document is waiting") {
		t.Errorf("nothing left: %+v", out)
	}
	off := false
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), club.Key, attrchange.Patch{On: &off}); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(t, cs, "fill_attribute", m{"attribute": "Club"}); !isErr || !strings.Contains(text, "is off") {
		t.Errorf("off: %q", text)
	}
	sam := dial(t, srv, "sam-token", who.options())
	if text, isErr := call(t, sam, "fill_attribute", m{"attribute": "Flat"}); !isErr || text != "not allowed for this account" {
		t.Errorf("no right: %q", text)
	}
	if len(who.asked) != 0 || f.queued(t) != 0 {
		t.Errorf("asked %q, queued %d", who.asked, f.queued(t))
	}
}

func TestAFillTellsNothingOfDocumentsThePersonCannotSee(t *testing.T) {
	f := newFixture(t)
	a := f.flat(t)
	// The attribute applies only where Alex reads nothing.
	f.insert(t, `INSERT INTO attribute_collections (attribute_id, collection_id) VALUES (?, ?)`, a.ID, f.SamCol)
	f.insert(t, `UPDATE attributes SET everywhere = 0 WHERE id = ?`, a.ID)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	out := ok[filledOut](t, cs, "fill_attribute", m{"attribute": "Flat"})
	want := regexp.MustCompile(`^Archive: Claude wants to fill in the attribute ‘Flat’ on older documents\. You can see no document without it\. ` +
		`The AI goes through any in collections you can’t see, in the background\. (About \$\d+\.\d\d|Less than \$0\.01) in all, including any in collections you can’t see, ` +
		`on your own AI key\. This is an estimate, at the provider’s half price, which can take up to two days\. Nothing else on them changes\.$`)
	if len(who.asked) != 1 || !want.MatchString(who.asked[0]) {
		t.Errorf("asked %q", who.asked)
	}
	if out.Documents != 0 || strings.ContainsAny(out.Message, "0123456789") || f.queued(t) != 1 {
		t.Errorf("queued %d: %+v", f.queued(t), out)
	}
}

func TestAFillUnderACentIsNotLoggedAsAboutLessThan(t *testing.T) {
	f := owner(t)
	f.flat(t)
	f.Deps.Reprocess.Filer.(*fakeFiler).perDocument = 1
	cs := dial(t, f.serve(t), "alex-token", (&person{action: "accept"}).options())
	ok[filledOut](t, cs, "fill_attribute", m{"attribute": "Flat"})
	if n := f.count(t, `SELECT COUNT(*) FROM security_log WHERE detail ->> 'setting' = 'reprocess' AND detail ->> 'figure' = 'less than $0.01'`); n != 1 {
		t.Errorf("%d rows say less than a cent", n)
	}
}

func TestAFillDoesNotStartOnceItWouldCostFarMoreThanTheYes(t *testing.T) {
	f := owner(t)
	f.flat(t)
	// The third sizing is the start's own, after the yes was checked.
	f.Deps.Reprocess.Filer.(*fakeFiler).dearerFrom = 3
	cs := dial(t, f.serve(t), "alex-token", (&person{action: "accept"}).options())
	text, isErr := call(t, cs, "fill_attribute", m{"attribute": "Flat"})
	if !isErr || !strings.Contains(text, "would cost changed") || f.queued(t) != 0 {
		t.Errorf("queued %d: %v %q", f.queued(t), isErr, text)
	}
}

func TestAFillByAManagerWithoutViewStartsAndCountsNoDocument(t *testing.T) {
	f := owner(t)
	f.flat(t)
	by := f.Deps.Verifier.(tokenVerifier).by
	blind := f.Alex
	blind.Perms &^= authz.View
	by["alex-token"] = blind
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	out := ok[filledOut](t, cs, "fill_attribute", m{"attribute": "Flat"})
	if out.Documents != 0 || f.queued(t) != 2 {
		t.Errorf("queued %d: %+v", f.queued(t), out)
	}
	if len(who.asked) != 1 || regexp.MustCompile(`\d+ documents?\b`).MatchString(who.asked[0]+out.Message) {
		t.Errorf("asked %q, said %q", who.asked, out.Message)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM security_log WHERE detail ->> 'setting' = 'reprocess' AND detail ->> 'action' = 'started'`); n != 1 {
		t.Errorf("logged %d times", n)
	}
}
