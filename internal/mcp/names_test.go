package mcp

import "testing"

func TestATagNamedInCapitalsIsTheSameTag(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Alex)
	edit := func(op, tag string, doc int64) {
		t.Helper()
		ok[m](t, cs, "bulk_edit", m{"ids": []int64{doc}, "op": op, "value": m{"name": tag}})
	}
	edit("add_tag", "Ärger", f.AlexDoc)
	// On none of the asked documents, but a tag that is there to see.
	edit("remove_tag", "ÄRGER", f.SamDoc)
	edit("remove_tag", "ÄRGER", f.AlexDoc)
	var n int
	if err := f.DB.R.QueryRow(`SELECT COUNT(*) FROM document_tags dt JOIN tags t ON t.id = dt.tag_id WHERE t.name = 'Ärger'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the tag is still on %d documents, %v", n, err)
	}
}
