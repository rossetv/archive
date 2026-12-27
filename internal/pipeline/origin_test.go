package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/reprocess"
)

// origin is the Origin filed for a document, "" for none.
func (e *env) origin(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT COALESCE((SELECT v.name FROM document_values j JOIN attribute_values v ON v.id = j.value_id
		JOIN attributes a ON a.id = j.attribute_id AND a.key = 'origin' WHERE j.document_id = ?), '')`, id)
}

// drawn is mixedPDF with the body of its one page replaced.
func drawn(body string) []byte {
	const mark = "BT /F1 12 Tf 50 700 Td (x) Tj ET"
	data := mixedPDF("x")
	old := fmt.Sprintf("<< /Length %d >>\nstream\n%s", len(mark), mark)
	return bytes.Replace(data, []byte(old), []byte(fmt.Sprintf("<< /Length %d >>\nstream\n%s", len(body), body)), 1)
}

// underPicture is a page that is a picture with the text laid over it, as a
// scanner's software writes one.
func underPicture(text string) []byte {
	return drawn("q 600 0 0 700 0 0 cm /Im1 Do Q BT /F1 12 Tf 50 700 Td (" + text + ") Tj ET")
}

func locked() []byte {
	o := strings.Repeat("0", 64)
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] >>",
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /P -4 /O <%s> /U <%s> >>", o, o)}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, x := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, x)
	}
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, x := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", x)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Encrypt 4 0 R /ID [<00112233445566778899aabbccddeeff> <00112233445566778899aabbccddeeff>] >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, at)
	return b.Bytes()
}

var longText = strings.Repeat("The quarterly statement of the household account. ", 8)

func TestOriginIsToldFromTheFileWithNoAIAndKeptWhenReadAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, file, want string
		data             []byte
	}{
		{"typed", "a.pdf", "Digital-born", pdfOf(billText)},
		{"only drawings", "a.pdf", "Digital-born", drawn("100 100 200 200 re S")},
		{"broken letters", "a.pdf", "Digital-born", pdfOf(strings.Repeat("a b c d e f ", 8))},
		{"a scan", "a.pdf", "Scanned", mixedPDF(scanPage, scanPage)},
		{"a scan with only a stamp", "a.pdf", "Scanned", underPicture("Scanned with SomeApp, page 1 of 1")},
		{"a scanned receipt with its short text", "a.pdf", "Digital-born", underPicture("Corner Shop 12 Sample Street, milk 1.20, bread 2.40, coffee beans 8.90, " +
			"apples 3.10, total 15.60 EUR, paid by card, thank you and come again")},
		{"a scan with its text", "a.pdf", "Digital-born", underPicture(longText)},
		{"text and scans", "a.pdf", "Digital-born", mixedPDF(scanPage, billText)},
		{"a photo", "a.jpg", "Scanned", jpegPhoto()},
		{"locked", "a.pdf", "", locked()},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			e.noKey.Store(true)
			e.on(t, "origin")
			id := e.upload(t, c.file, c.data)
			e.jobsIdle(t)
			if got := e.origin(t, id); got != c.want {
				t.Fatalf("origin %q, want %q", got, c.want)
			}
			if _, _, err := e.p.Rerun(context.Background(), e.alex, []int64{id}, "text", 0); err != nil {
				t.Fatal(err)
			}
			e.jobsIdle(t)
			if got := e.origin(t, id); got != c.want {
				t.Errorf("read again: origin %q, want %q", got, c.want)
			}
		})
	}
}

func TestAnOriginRunFillsOnlyAnEmptyOriginAndNeverOverAHandMark(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	empty := e.file(t, "A bill")
	hand := e.file(t, "A letter")
	set := e.file(t, "A ticket")
	gone := e.file(t, "Gone")
	e.on(t, "origin")
	e.exec(t, `INSERT INTO document_by_hand (document_id, attribute_id) SELECT ?, id FROM attributes WHERE key = 'origin'`, hand)
	e.exec(t, `INSERT INTO document_values (document_id, attribute_id, value_id, one)
		SELECT ?, a.id, v.id, 1 FROM attributes a, attribute_values v WHERE a.key = 'origin' AND v.name = 'Scanned'`, set)
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, gone)
	r := e.run(t, "origin", "origin", false, "origin")
	for _, c := range []struct {
		doc     int64
		outcome reprocess.Outcome
		want    string
	}{{empty, reprocess.Changed, "Digital-born"}, {hand, reprocess.Same, ""}, {set, reprocess.Same, "Scanned"}, {gone, reprocess.Same, ""}} {
		h := &held{}
		if err := e.p.Look(context.Background(), r, c.doc, h); err != nil {
			t.Fatal(err)
		}
		if len(h.outcomes) != 1 || h.outcomes[0] != c.outcome || e.origin(t, c.doc) != c.want {
			t.Errorf("document %d: %v %q, want %v %q", c.doc, h.outcomes, e.origin(t, c.doc), c.outcome, c.want)
		}
	}
	if n := e.str(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND was_set = 0`, r.Batch); n != "1" {
		t.Errorf("%s entries under the batch", n)
	}
}

func TestOriginWaitsForTheCollectionWhereItAppliesOnlyInSome(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "origin")
	e.exec(t, `INSERT INTO collections (name) VALUES ('Work')`)
	e.exec(t, `UPDATE attributes SET everywhere = 0 WHERE key = 'origin'`)
	e.exec(t, `INSERT INTO attribute_collections (attribute_id, collection_id) SELECT a.id, c.id FROM attributes a, collections c
		WHERE a.key = 'origin' AND c.name = 'Work'`)
	e.exec(t, `INSERT INTO collection_rules (collection_id, kind, value, position) SELECT id, 'ai', 'work matters', 1 FROM collections WHERE name = 'Work'`)
	rule := e.str(t, `SELECT id FROM collection_rules`)
	e.fake.set("matched_collection_rules", []any{jsonNumber(rule)})
	if got := e.origin(t, e.file(t, "A work letter")); got != "Digital-born" {
		t.Errorf("origin %q", got)
	}
}

func (e *env) attributes(t *testing.T) attributes.Set {
	t.Helper()
	set, err := attributes.Load(context.Background(), e.db.R)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func jsonNumber(s string) int64 {
	var n int64
	_, _ = fmt.Sscan(s, &n)
	return n
}

func TestOriginNeverReachesTheAI(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "origin")
	if hasAdded(e.attributes(t)) {
		t.Error("Origin makes the form hold added attributes")
	}
	e.on(t, "about")
	e.fake.mu.Lock()
	e.fake.refuse = refusesAttributes
	e.fake.mu.Unlock()
	id := e.file(t, "A bill")
	if got := e.str(t, `SELECT group_concat(a.key) FROM attribute_fills f JOIN attributes a ON a.id = f.attribute_id WHERE f.document_id = ?`, id); got != "about" {
		t.Errorf("fills queued for %s", got)
	}
	if strings.Contains(e.lastBody(), "Digital-born") {
		t.Error("Origin was sent")
	}
}

func TestAnOriginRunAsksAgainForADocumentBeingRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	id := e.file(t, "A bill")
	e.on(t, "origin")
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, id)
	h := &held{}
	if err := e.p.Look(context.Background(), e.run(t, "origin", "origin", false, "origin"), id, h); err != nil {
		t.Fatal(err)
	}
	if len(h.outcomes) != 1 || h.outcomes[0] != reprocess.Again || e.origin(t, id) != "" {
		t.Errorf("outcomes %v, origin %q", h.outcomes, e.origin(t, id))
	}
}
