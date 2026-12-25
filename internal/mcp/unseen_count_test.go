package mcp

import "testing"

// tagOn makes a tag and puts it on the documents.
func (f *fixture) tagOn(t *testing.T, name string, docs ...int64) int64 {
	t.Helper()
	id := f.insert(t, `INSERT INTO tags (name) VALUES (?)`, name)
	for _, doc := range docs {
		f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, doc, id)
	}
	return id
}

func TestAQuestionAboutNoDocumentTheReaderSeesDoesNotSayNoneChanges(t *testing.T) {
	f := noTrash(t)
	gone := f.tagOn(t, "gone", f.SamDoc)
	kept := f.tagOn(t, "kept", f.AlexDoc)
	f.toTrash(t, f.SamDoc)
	cs, who := f.talking(t, "decline")

	call(t, cs, "delete_value", m{"kind": "tag", "id": gone})
	call(t, cs, "delete_value", m{"kind": "tag", "ids": []int64{gone, kept}})
	call(t, cs, "rename_value", m{"kind": "tag", "id": gone, "name": "kept"})
	if len(who.asked) != 3 {
		t.Fatalf("asked %q", who.asked)
	}
	has(t, who.asked[0], ": no document you can see changes.")
	has(t, who.asked[1], "‘gone’ (no document you can see changes)", "‘kept’ (1 document)")
	has(t, who.asked[2], "merged: no document you can see changes, and")
}
