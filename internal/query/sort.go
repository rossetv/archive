package query

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/rossetv/archive/internal/db"
)

// Sort is the order of a document list.
type Sort string

// The sorts. Best is only valid with a search text.
const (
	SortBest   Sort = "best"
	SortNewest Sort = "newest"
	SortOldest Sort = "oldest"
	SortAdded  Sort = "added"
	SortTitle  Sort = "title"
)

// ParseSort validates s; empty means newest, or best when there is a search.
func ParseSort(s string, hasQ bool) (Sort, error) {
	switch Sort(s) {
	case "":
		if hasQ {
			return SortBest, nil
		}
		return SortNewest, nil
	case SortBest:
		if !hasQ {
			return "", errors.New("sort best needs a search")
		}
		return SortBest, nil
	case SortNewest, SortOldest, SortAdded, SortTitle:
		return Sort(s), nil
	}
	return "", fmt.Errorf("unknown sort %q", s)
}

// KeyExpr is the SQL value a list is ordered by, to select next to each row
// so the last row can make the next cursor. Best has none (rank is computed).
func KeyExpr(alias string, s Sort) string {
	switch s {
	// An undated document takes a key past the far end, so those come last in
	// one group under either date sort.
	case SortNewest:
		return "COALESCE(" + alias + ".doc_date, '')"
	case SortOldest:
		return "COALESCE(" + alias + ".doc_date, '9999-99-99')"
	// Never null; wrapped to match its index and no other query's ORDER BY.
	case SortAdded:
		return "COALESCE(" + alias + ".created_at, 0)"
	case SortTitle:
		return alias + ".title COLLATE " + db.Natural
	}
	return "0"
}

func desc(s Sort) bool { return s == SortNewest || s == SortAdded }

// OrderBy is the ORDER BY body for s, ending on the id so order is total.
// Best orders by the caller's rank first; this gives only its tiebreak.
func OrderBy(alias string, s Sort) string {
	dir := " ASC"
	if desc(s) {
		dir = " DESC"
	}
	if s == SortBest {
		return alias + ".id" + dir
	}
	return KeyExpr(alias, s) + dir + ", " + alias + ".id" + dir
}

// Cursor marks where a page ended. Key is the last row's KeyExpr value as
// text; ID its document id. For best, only Offset is used.
type Cursor struct {
	Key    string `json:"k,omitempty"`
	ID     int64  `json:"i,omitempty"`
	Offset int    `json:"o,omitempty"`
}

// Encode returns the opaque text form.
func (c Cursor) Encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor parses Encode's output. Empty text is the first page.
func DecodeCursor(s string) (*Cursor, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	var c Cursor
	if err != nil || json.Unmarshal(b, &c) != nil || c.ID < 0 || c.Offset < 0 {
		return nil, errors.New("bad cursor")
	}
	return &c, nil
}

// CursorClause returns the condition that keeps rows after the cursor in the
// order of s, to AND onto Where. It is empty for a nil cursor and for best,
// which pages by Cursor.Offset instead.
func CursorClause(alias string, s Sort, c *Cursor) (string, []any, error) {
	if c == nil || s == SortBest {
		return "", nil, nil
	}
	var key any = c.Key
	if s == SortAdded {
		n, err := strconv.ParseInt(c.Key, 10, 64)
		if err != nil {
			return "", nil, errors.New("bad cursor")
		}
		key = n
	}
	op := ">"
	if desc(s) {
		op = "<"
	}
	k := KeyExpr(alias, s)
	// The first condition alone lets an index seek to the cursor.
	return k + " " + op + "= ? AND (" + k + " " + op + " ? OR " + alias + ".id " + op + " ?)",
		[]any{key, key, c.ID}, nil
}
