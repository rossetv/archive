package mcp

import (
	"context"
	"strings"
	"testing"
)

func TestUndoingAListChangeCountsOnlyWhatTheReaderSees(t *testing.T) {
	for name, c := range map[string]struct {
		make       func(*testing.T) *fixture
		live       bool
		want, lack string
	}{
		"only the Trash, unseen":    {make: noTrash, want: `"ok":true`, lack: `"restored"`},
		"one live and one unseen":   {make: noTrash, live: true, want: `"restored":1`},
		"one live and one in Trash": {make: owner, live: true, want: `"restored":2`},
		"only the Trash":            {make: owner, want: `"restored":1`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := c.make(t)
			docs := []int64{f.SamDoc}
			if c.live {
				docs = append(docs, f.AlexDoc)
			}
			tag := f.tagOn(t, "gone", docs...)
			f.toTrash(t, f.SamDoc)
			cs, _ := f.talking(t, "accept")
			text, isErr := call(t, cs, "delete_value", m{"kind": "tag", "id": tag})
			if isErr {
				t.Fatal(text)
			}
			text, isErr = call(t, cs, "undo", m{"batch": batchOf(t, text)})
			if isErr || !strings.Contains(text, c.want) || c.lack != "" && strings.Contains(text, c.lack) {
				t.Errorf("answered %v %s", isErr, text)
			}
			if n := f.count(t, `SELECT COUNT(*) FROM document_tags j JOIN tags t ON t.id = j.tag_id WHERE t.name = 'gone'`); n != len(docs) {
				t.Errorf("%d tags brought back, want %d", n, len(docs))
			}
		})
	}
}

func TestSomebodyElsesListChangeIsAskedAboutWithoutACountTheTrashIsIn(t *testing.T) {
	for name, seesTrash := range map[string]bool{"without the Trash": false, "with the Trash": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := noTrash(t)
			if seesTrash {
				f = owner(t)
			}
			tag := f.tagOn(t, "gone", f.SamDoc, f.AlexDoc)
			f.toTrash(t, f.SamDoc)
			if err := f.Deps.Taxonomy.Delete(context.Background(), byPerson(f.Alex), "tag", tag); err != nil {
				t.Fatal(err)
			}
			var batch string
			if err := f.DB.R.QueryRow(`SELECT batch FROM value_changes`).Scan(&batch); err != nil {
				t.Fatal(err)
			}
			cs, who := f.talking(t, "decline")
			call(t, cs, "undo", m{"batch": batch})
			if len(who.asked) != 1 || strings.Contains(who.asked[0], "(2 documents)") != seesTrash ||
				!seesTrash && strings.Contains(who.asked[0], "document") {
				t.Errorf("asked %q", who.asked)
			}
		})
	}
}
