package pipeline

import "testing"

func TestAFilingRecordsItsTagsIgnoringAccents(t *testing.T) {
	e := newEnv(t, 0)
	e.fake.set("tags", []string{"zoo", "Éire", "house"})
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	got := e.str(t, `SELECT group_concat(json_extract(value, '$.name')) FROM history, json_each(history.new) WHERE document_id = ? AND field = 'tags'`, id)
	if got != "Éire,house,zoo" {
		t.Errorf("tags recorded as %q", got)
	}
}
