package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
)

// alexHistory adds a history entry to Alex's document and returns its id.
func alexHistory(f *sweepFixture) int64 {
	ctx := context.Background()
	var id int64
	err := f.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, user_id, field, old, new)
			VALUES (?, 1, ?, 'title', '"Old"', '"New"')`, f.AlexDoc, f.Alex)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return nil
	})
	if err != nil {
		panic(err)
	}
	return id
}

// alexPair asks which to keep of Alex's document and a second scan of it, and
// returns the pair's id.
func alexPair(f *sweepFixture) int64 {
	ctx := context.Background()
	var id int64
	err := f.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
			SELECT collection_id, owner_id, title, status, filename, mime, sha256, source, 2, 2 FROM documents WHERE id = ?`, f.AlexDoc)
		if err != nil {
			return err
		}
		second, err := res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO copy_pairs (old_id, new_id, asks_id, state, look, created_at) VALUES (?1, ?2, ?2, 'open', '{}', 2)`,
			f.AlexDoc, second)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		panic(err)
	}
	return id
}

func alexDocPath(f *sweepFixture, suffix string) string {
	return fmt.Sprintf("/api/documents/%d%s", f.AlexDoc, suffix)
}

func alexBody(s string) *strings.Reader { return strings.NewReader(s) }

// missingDocPath is alexDocPath aimed at an id that does not exist.
func missingDocPath(suffix string) string {
	return fmt.Sprintf("/api/documents/%d%s", missingID, suffix)
}

// sweepDocument has one row per document route; see sweepCase. Sam may not
// empty the Trash, so deleting for good is refused outright (403) or finds
// nothing (404).
var sweepDocument = []sweepCase{
	{Route: "GET /api/documents/{id}/review", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/review"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/review"), nil)
	}},
	{Route: "GET /api/documents/{id}/places", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/places"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/places"), nil)
	}},
	{Route: "GET /api/documents/{id}", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, ""), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath(""), nil)
	}},
	{Route: "GET /api/documents/{id}/kept", Allow: []int{http.StatusOK}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/kept"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/kept"), nil)
	}},
	{Route: "GET /api/documents/{id}/text", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/text?page=1&q=bill"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/text?page=1&q=bill"), nil)
	}},
	{Route: "GET /api/documents/{id}/pages/{n}", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/pages/1"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/pages/1"), nil)
	}},
	{Route: "GET /api/documents/{id}/sizes", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/sizes"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/sizes"), nil)
	}},
	{Route: "GET /api/documents/{id}/matches", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/matches?q=alex"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/matches?q=alex"), nil)
	}},
	{Route: "GET /api/documents/{id}/thumb", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/thumb"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/thumb"), nil)
	}},
	{Route: "GET /api/documents/{id}/download", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", alexDocPath(f, "/download"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", missingDocPath("/download"), nil)
	}},
	{Route: "PATCH /api/documents/{id}", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "PATCH", alexDocPath(f, ""), alexBody(`{"title":"hijacked"}`))
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "PATCH", missingDocPath(""), alexBody(`{"title":"hijacked"}`))
	}},
	{Route: "POST /api/documents/{id}/rerun", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", alexDocPath(f, "/rerun"), alexBody(`{"what":"text"}`))
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", missingDocPath("/rerun"), alexBody(`{"what":"text"}`))
	}},
	{Route: "POST /api/documents/{id}/trash", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", alexDocPath(f, "/trash"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", missingDocPath("/trash"), nil)
	}},
	{Route: "POST /api/documents/{id}/restore", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", alexDocPath(f, "/restore"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", missingDocPath("/restore"), nil)
	}},
	{Route: "DELETE /api/documents/{id}", Allow: []int{http.StatusForbidden, http.StatusNotFound}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", alexDocPath(f, ""), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", missingDocPath(""), nil)
	}},
	{Route: "POST /api/documents/{id}/no-date", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", alexDocPath(f, "/no-date"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", missingDocPath("/no-date"), nil)
	}},
	{Route: "POST /api/documents/{id}/confirm", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", alexDocPath(f, "/confirm"), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", missingDocPath("/confirm"), nil)
	}},
	{Route: "POST /api/documents/{id}/unlock", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", alexDocPath(f, "/unlock"), alexBody(`{"password":"heron"}`))
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", missingDocPath("/unlock"), alexBody(`{"password":"heron"}`))
	}},
	{Route: "GET /api/unlocks/{try}", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/unlocks/"+alexTry, nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/unlocks/no-such-try", nil)
	}},
	{Route: "POST /api/copies/{id}/answer", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", fmt.Sprintf("/api/copies/%d/answer", alexPair(f)), alexBody(`{"answer":"new"}`))
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", fmt.Sprintf("/api/copies/%d/answer", missingID), alexBody(`{"answer":"new"}`))
	}},
	{Route: "POST /api/history/{hid}/undo", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", fmt.Sprintf("/api/history/%d/undo", alexHistory(f)), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "POST", fmt.Sprintf("/api/history/%d/undo", missingID), nil)
	}},
}

// patchByValueID has one row per field that takes a taxonomy value by id:
// Sam edits his own document with the id of a value only Alex's document uses,
// and must be told what he is told for an id that does not exist.
func patchByValueID() []sweepCase {
	var rows []sweepCase
	for _, field := range []string{"sender", "type", "person"} {
		body := func(id int) *strings.Reader { return alexBody(fmt.Sprintf(`{%q:{"id":%d}}`, field, id)) }
		rows = append(rows, sweepCase{Route: "PATCH /api/documents/{id}", Allow: []int{http.StatusBadRequest},
			Call: func(f *sweepFixture) *http.Request {
				return f.as(f.Sam, "PATCH", fmt.Sprintf("/api/documents/%d", f.SamDoc), body(9001))
			},
			Missing: func(f *sweepFixture) *http.Request {
				return f.as(f.Sam, "PATCH", fmt.Sprintf("/api/documents/%d", f.SamDoc), body(missingID))
			}})
	}
	tag := func(id int) *strings.Reader { return alexBody(fmt.Sprintf(`{"add_tags":[{"id":%d}]}`, id)) }
	return append(rows, sweepCase{Route: "PATCH /api/documents/{id}", Allow: []int{http.StatusBadRequest},
		Call: func(f *sweepFixture) *http.Request {
			return f.as(f.Sam, "PATCH", fmt.Sprintf("/api/documents/%d", f.SamDoc), tag(9001))
		},
		Missing: func(f *sweepFixture) *http.Request {
			return f.as(f.Sam, "PATCH", fmt.Sprintf("/api/documents/%d", f.SamDoc), tag(missingID))
		}})
}
