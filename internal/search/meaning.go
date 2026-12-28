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

// Prep is how text is made ready before it is embedded: with the document's
// title and sender, and its sentences beside it. A vector of an older kind stays
// in use until the document is embedded again.
const Prep = 2

// StoreEmbeddings replaces a document's vectors; vecs[i] belongs to chunks[i].
func StoreEmbeddings(ctx context.Context, tx *sql.Tx, docID int64, model string, chunks []Chunk, vecs [][]float32) error {
	if len(chunks) != len(vecs) {
		return fmt.Errorf("search: %d chunks but %d vectors", len(chunks), len(vecs))
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE document_id = ?`, docID); err != nil {
		return fmt.Errorf("search: clear embeddings: %w", err)
	}
	for i, c := range chunks {
		scale, blob := pack(vecs[i])
		if _, err := tx.ExecContext(ctx, `INSERT INTO embeddings (document_id, chunk, page, model, scale, vec, prep) VALUES (?,?,?,?,?,?,?)`,
			docID, c.Index, c.Page, model, scale, blob, Prep); err != nil {
			return fmt.Errorf("search: write embedding: %w", err)
		}
	}
	return nil
}

// pack is a vector as it is stored.
func pack(vec []float32) (scale float32, blob []byte) {
	scale, q := ai.Quantize(vec)
	blob = make([]byte, len(q))
	for i, x := range q {
		blob[i] = byte(x)
	}
	return scale, blob
}

// score is how close a stored vector is to a quantised query; buf is reused.
func score(qScale float32, qv []int8, scale float32, blob []byte, buf *[]int8) float32 {
	*buf = (*buf)[:0]
	for _, b := range blob {
		*buf = append(*buf, int8(b)) //nolint:gosec // the bytes are int8 values
	}
	return ai.Dot(qScale, qv, scale, *buf)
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
	out, err := nearest(ctx, r, p, f, model, vec)
	if err != nil {
		return nil, err
	}
	return out[:min(k, len(out))], nil
}

// nearest is the best chunk of every document p may see that matches f and
// extra, best first.
func nearest(ctx context.Context, r DBTX, p authz.Principal, f query.Filter, model string, vec []float32, extra ...query.Clause) ([]Match, error) {
	qScale, qv := ai.Quantize(vec)
	where, args := query.Where(p, f, "d", query.FacetNone, extra...)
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
		s := score(qScale, qv, scale, blob, &buf)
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
	return out, nil
}

// Floor is how close a document has to be to count as close in meaning, for a
// model it has been measured for.
func Floor(model string) (float32, bool) {
	switch model {
	case "text-embedding-3-small":
		return limits.MeaningFloorSmall, true
	case "text-embedding-3-large":
		return limits.MeaningFloorLarge, true
	}
	return 0, false
}

// Near is a document close in meaning. Quote is the sentence that came close,
// empty when none may be quoted; Page is the quote's page, or else that of the
// best chunk.
type Near struct {
	DocID int64
	Page  int
	Score float32
	Quote string
}

// Close returns up to k documents p may see, that match f's filters and are at
// least as close to vec as the model's Floor, nearest first. Where f.Q is set,
// the documents that match it by their words are left out.
func Close(ctx context.Context, r DBTX, p authz.Principal, f query.Filter, model string, vec []float32, k int) ([]Near, error) {
	floor, ok := Floor(model)
	if !ok || k <= 0 {
		return nil, nil
	}
	var extra []query.Clause
	if words, ok := MatchClause(p, f.Q); ok {
		extra = append(extra, query.Clause{SQL: "NOT (" + words.SQL + ")", Args: words.Args})
	}
	found, err := nearest(ctx, r, p, f, model, vec, extra...)
	if err != nil {
		return nil, err
	}
	var out []Near
	for _, m := range found {
		if len(out) == k || m.Score < floor {
			break
		}
		out = append(out, Near{DocID: m.DocID, Page: m.Page, Score: m.Score})
	}
	return out, quote(ctx, r, p, model, vec, out)
}
