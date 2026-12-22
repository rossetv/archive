package search

import (
	"context"
	"database/sql"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
)

// Chunk is a piece of document text to embed. Page is the page it starts on.
type Chunk struct {
	Index int
	Page  int
	Text  string
}

// Chunks cuts the pages into windows of limits.ChunkChars runes that overlap
// by limits.ChunkOverlap, in page order. Blank windows are dropped. It holds no
// more than a page and a window at a time, and ends at the first error.
func Chunks(pages iter.Seq2[PageText, error]) iter.Seq2[Chunk, error] {
	const step = limits.ChunkChars - limits.ChunkOverlap
	type start struct{ at, page int }
	return func(yield func(Chunk, error) bool) {
		var held []rune    // the text from the start of the next window on
		var starts []start // where pages begin in it, its own page first
		begun, index := false, 0
		window := func() bool {
			for len(starts) > 1 && starts[1].at <= 0 {
				starts = starts[1:]
			}
			text := strings.TrimSpace(string(held[:min(limits.ChunkChars, len(held))]))
			if text == "" {
				return true
			}
			index++
			return yield(Chunk{Index: index - 1, Page: starts[0].page, Text: text}, nil)
		}
		for p, err := range pages {
			if err != nil {
				yield(Chunk{}, err)
				return
			}
			if begun {
				held = append(held, '\n')
			}
			starts = append(starts, start{len(held), p.Page})
			held = append(held, []rune(p.Text)...)
			begun = begun || len(held) > 0
			for len(held) > limits.ChunkChars {
				if !window() {
					return
				}
				held = held[step:]
				for i := range starts {
					starts[i].at -= step
				}
			}
			held = slices.Clone(held) // lets go of the page
		}
		if len(held) > 0 {
			window()
		}
	}
}

// StoreEmbeddings replaces a document's vectors; vecs[i] belongs to chunks[i].
func StoreEmbeddings(ctx context.Context, tx *sql.Tx, docID int64, model string, chunks []Chunk, vecs [][]float32) error {
	if len(chunks) != len(vecs) {
		return fmt.Errorf("search: %d chunks but %d vectors", len(chunks), len(vecs))
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE document_id = ?`, docID); err != nil {
		return fmt.Errorf("search: clear embeddings: %w", err)
	}
	for i, c := range chunks {
		scale, q := ai.Quantize(vecs[i])
		blob := make([]byte, len(q))
		for j, x := range q {
			blob[j] = byte(x)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO embeddings (document_id, chunk, page, model, scale, vec) VALUES (?,?,?,?,?,?)`,
			docID, c.Index, c.Page, model, scale, blob); err != nil {
			return fmt.Errorf("search: write embedding: %w", err)
		}
	}
	return nil
}

// Match is the best chunk of one document for a meaning search.
type Match struct {
	DocID int64
	Page  int
	Score float32
}

// Similar returns the k documents p may see (matching f's filters, not f.Q)
// whose best chunk is closest to vec, best first. Only chunks of documents in
// scope are read, one row at a time; memory is one small entry per document.
// Chunks made by another model are ignored.
func Similar(ctx context.Context, r DBTX, p authz.Principal, f query.Filter, model string, vec []float32, k int) ([]Match, error) {
	if k <= 0 {
		return nil, nil
	}
	qScale, qv := ai.Quantize(vec)
	where, args := query.Where(p, f, "d", query.FacetNone)
	args = append([]any{model}, args...)
	rows, err := r.QueryContext(ctx, `SELECT e.document_id, e.page, e.scale, e.vec FROM embeddings e
		JOIN documents d ON d.id = e.document_id WHERE e.model = ? AND `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("search: scan embeddings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	best := map[int64]Match{}
	var buf []int8
	for rows.Next() {
		var id int64
		var page int
		var scale float32
		var blob []byte
		if err := rows.Scan(&id, &page, &scale, &blob); err != nil {
			return nil, fmt.Errorf("search: scan embeddings: %w", err)
		}
		buf = buf[:0]
		for _, b := range blob {
			buf = append(buf, int8(b))
		}
		s := ai.Dot(qScale, qv, scale, buf)
		if cur, ok := best[id]; !ok || s > cur.Score {
			best[id] = Match{DocID: id, Page: page, Score: s}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: scan embeddings: %w", err)
	}
	out := make([]Match, 0, len(best))
	for _, m := range best {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Match) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return int(a.DocID - b.DocID)
	})
	if len(out) > k {
		out = out[:k]
	}
	return out, nil
}
