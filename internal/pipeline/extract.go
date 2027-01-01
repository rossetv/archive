package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"log/slog"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/textcheck"
)

// classifyPayload says the reading model was given up on, so the pages it left
// are read again once the AI settings are saved.
type classifyPayload struct {
	GaveUp bool `json:"gave_up,omitempty"`
}

// ocrPayload tells the OCR job which pages to read. No pages means all of
// them. Replace holds the new text back until every page is read, so a failed
// re-read leaves the old text in place.
type ocrPayload struct {
	Pages   []int  `json:"pages,omitempty"`
	Replace bool   `json:"replace,omitempty"`
	Restore *filed `json:"restore,omitempty"`
}

// extractPayload asks for every page to be read again, or carries a restart on
// to the reading.
type extractPayload struct {
	ForceOCR  bool   `json:"force_ocr,omitempty"`
	KeepBlank bool   `json:"keep_blank,omitempty"` // a restart does not pay for blank pages again
	Restore   *filed `json:"restore,omitempty"`
}

// extract reads the text layer of a stored PDF page by page. Pages with a
// usable layer keep it; the rest, and every page of a forced re-read, go to
// OCR. Photos go to OCR whole.
func (p *Pipeline) extract(ctx context.Context, job jobs.Job) error {
	d, ok, err := p.load(ctx, job.DocumentID)
	if err != nil || !ok {
		return err
	}
	var pl extractPayload
	payloadOf(job, &pl)
	if err := p.setStep(ctx, d.id, stepReading); err != nil {
		return err
	}
	if err := p.decoding.Acquire(ctx, 1); err != nil {
		return err
	}
	defer p.decoding.Release(1)
	thumbnail := func() { pdf.SaveThumbnail(ctx, p.PDF, p.Heavy, p.Files, d.sha, d.mime) }
	if strings.HasPrefix(d.mime, "image/") {
		thumbnail()
		// A picture is scanned, whatever is in it.
		if err := p.noteOrigin(ctx, d.id, false); err != nil {
			return err
		}
		return p.finishExtract(ctx, d.id, 1, nil, nil, false, pl)
	}

	path, err := p.Files.Path(d.sha)
	if err != nil {
		return fileProblem(err)
	}
	doc, err := p.PDF.Open(ctx, path)
	if errors.Is(err, pdf.ErrEncrypted) && p.Unlock != nil {
		_, unlockErr := p.Unlock(ctx, d.id)
		locked := d.sha
		var loadErr error
		if d, ok, loadErr = p.load(ctx, d.id); loadErr != nil || !ok {
			return loadErr
		}
		// The paper's file says whether it was unlocked: a write can fail and
		// still stand.
		switch {
		case d.sha != locked:
			if path, err = p.Files.Path(d.sha); err != nil {
				return fileProblem(err)
			}
			doc, err = p.PDF.Open(ctx, path)
		case unlockErr != nil:
			return fileProblem(fmt.Errorf("%w: %w", errUnlock, unlockErr))
		}
	}
	if err != nil {
		thumbnail()
	}
	switch {
	case errors.Is(err, pdf.ErrEncrypted):
		return p.needsLook(ctx, d.id, store.ReasonLocked, "")
	case errors.Is(err, pdf.ErrTooManyPages):
		return p.needsLook(ctx, d.id, "Too many pages", "")
	case errors.Is(err, pdf.ErrInvalid):
		return p.needsLook(ctx, d.id, "Could not be read as a PDF", "")
	case errors.Is(err, fs.ErrNotExist):
		return p.needsLook(ctx, d.id, "This file could not be read", "")
	case errors.Is(err, pdf.ErrFailed), errors.Is(err, pdf.ErrUnread):
		return fileProblem(err)
	case err != nil:
		return err // the engine failing to start does not name the file
	}
	defer func() { _ = doc.Close(context.WithoutCancel(ctx)) }()
	if err := p.restartCounts(ctx, d.id); err != nil {
		return err
	}
	engine, err := p.engineTime(ctx, d.id, doc)
	if err != nil {
		return err
	}
	defer engine.save(ctx)

	texts := make([]string, doc.Pages)
	// A page whose text cannot be got is read from its picture instead; only a
	// file with no page that works is a problem.
	broken := map[int]bool{}
	// A page that somebody wrote on is read from its picture, whatever its text.
	added := map[int]bool{}
	var standing map[int]bool
	last, left := doc.Pages, limits.MaxDocumentTextBytes
	pageCut := false
	for n := 1; n <= last; n++ {
		if engine.spent(ctx) {
			if standing, err = p.storedLayer(ctx, d.id, n, texts); err != nil {
				return err
			}
			for ; n <= last; n++ {
				broken[n] = !standing[n]
			}
			break
		}
		text, err := p.pageText(doc, ctx, n)
		if err != nil {
			broken[n] = true
			if ctx.Err() != nil || errors.Is(err, pdf.ErrClosed) || mayPass(err, job) || len(broken) == doc.Pages {
				return fileProblem(err)
			}
			continue
		}
		if text.Size > len(text.Kept) {
			pageCut = true
			slog.Warn("a page's text was cut", "document", d.id, "page", n, "bytes", text.Size, "kept", len(text.Kept))
		}
		texts[n-1] = textcheck.Cut(text.Kept, left)
		added[n] = text.Added
		if left -= len(text.Kept); left < 0 {
			slog.Warn("a document's text was cut", "document", d.id, "page", n, "pages", doc.Pages, "limit", limits.MaxDocumentTextBytes)
			last = n
		}
	}
	layer := map[int]string{}
	var unread []int
	var need []bool
	var later error
	checked := last
	if !pl.ForceOCR {
		// Nothing read of the page where the room ran out would be kept either.
		if left < 0 {
			checked--
		}
		need = textcheck.NeedsReading(texts[:checked], func(i int) bool {
			has, err := false, errSpent
			if !engine.spent(ctx) {
				has, err = p.hasImage(doc, ctx, i+1)
			}
			if err != nil {
				if mayPass(err, job) {
					later = err
				}
				// A page that cannot be checked is read, unless its text is
				// good: the check failing says nothing is wrong with the file.
				good, _ := textcheck.Usable(texts[i : i+1])
				return !good
			}
			return has
		})
	}
	// Here, right after the file's other calls, it is drawn by the same process.
	thumbnail()
	if later != nil {
		return fileProblem(later)
	}
	wanted, err := p.originWanted(ctx, d.id)
	if err != nil {
		return err
	}
	if wanted && !engine.spent(ctx) {
		digital, known, err := p.digitalPages(ctx, doc, func(n int) (string, error) {
			// Read above, unless it failed, the document's room ran out or
			// the text holds what was added to the page.
			if n <= last && !broken[n] && !added[n] && left >= 0 {
				return texts[n-1], nil
			}
			if engine.spent(ctx) {
				return "", errSpent
			}
			t, err := doc.OwnText(ctx, n)
			return t.Kept, err
		})
		if err != nil {
			return fileProblem(err)
		}
		if known {
			if err := p.noteOrigin(ctx, d.id, digital); err != nil {
				return err
			}
		}
	}
	for n := 1; n <= doc.Pages; n++ {
		if pl.ForceOCR || n <= checked && (need[n-1] || added[n]) && !standing[n] || broken[n] {
			unread = append(unread, n)
			// Kept in case the reading comes back with nothing.
			if !pl.ForceOCR && textcheck.Typed(texts[n-1]) {
				layer[n] = texts[n-1]
			}
		} else {
			layer[n] = texts[n-1]
		}
	}
	// Before the reading is queued, which goes on from it.
	engine.save(ctx)
	return p.finishExtract(ctx, d.id, doc.Pages, layer, unread, pageCut || left < 0, pl)
}

// storedLayer fills texts, from page first on, with the typed text stored
// before, and gives the pages that stand as they are: those not still missed.
func (p *Pipeline) storedLayer(ctx context.Context, id int64, first int, texts []string) (map[int]bool, error) {
	rows, err := p.DB.R.QueryContext(ctx, `SELECT g.page, g.text, g.page IN (SELECT value FROM json_each(d.missed_pages))
		FROM pages g JOIN documents d ON d.id = g.document_id WHERE d.id = ? AND g.source = 'layer' AND g.page BETWEEN ? AND ?`, id, first, len(texts))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	standing := map[int]bool{}
	for rows.Next() {
		var n int
		var text string
		var missed bool
		if err := rows.Scan(&n, &text, &missed); err != nil {
			return nil, err
		}
		texts[n-1], standing[n] = text, !missed
	}
	return standing, rows.Err()
}

// finishExtract stores the typed layer of pages (all of a good page's text, and
// what a page to be read already carries), records the page
// count and queues OCR for the pages in unread, or classification when none
// are left. A photo is passed with no pages and read whole. On a forced
// re-read nothing is stored here: the old pages stay until OCR has the new ones.
func (p *Pipeline) finishExtract(ctx context.Context, id int64, pages int, layer map[int]string, unread []int, cut bool, pl extractPayload) error {
	force := pl.ForceOCR
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		if !force {
			// With no text at all, pages read as blank go too, to be read again,
			// except on a restart.
			if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE document_id = ?
				AND (page > ? OR source = 'layer' OR NOT ? AND NOT EXISTS
				(SELECT 1 FROM pages t WHERE t.document_id = pages.document_id AND trim(t.text, char(9, 10, 13, 32)) <> ''))`, id, pages, pl.KeepBlank); err != nil {
				return err
			}
			for n, t := range layer {
				if _, err := tx.ExecContext(ctx, `INSERT INTO pages (document_id, page, text, source) VALUES (?, ?, ?, 'layer')
					ON CONFLICT (document_id, page) DO NOTHING`, id, n, t); err != nil {
					return err
				}
			}
			if len(layer) > 0 {
				if err := p.indexStored(ctx, tx, id); err != nil {
					return err
				}
			}
			if err := missUnread(ctx, tx, id, pages, unread); err != nil {
				return err
			}
		}
		// A forced re-read keeps the old text for now, so what was said of it holds.
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET pages = ?, text_cut = max(text_cut, ?), updated_at = ? WHERE id = ?`, pages, cut && !force, p.Now().Unix(), id); err != nil {
			return err
		}
		if len(unread) == 0 && len(layer) > 0 {
			return p.next(ctx, tx, id, KindClassify, nil)
		}
		return p.next(ctx, tx, id, KindOCR, ocrPayload{Pages: unread, Replace: force, Restore: pl.Restore})
	})
	if err == nil {
		p.Queue.Wake()
	}
	return err
}

// missUnread records the pages still to be read: those in unread, and any with
// no text stored, that the model has not read before, and those it read in part.
func missUnread(ctx context.Context, tx *sql.Tx, id int64, pages int, unread []int) error {
	before, err := missedPages(ctx, tx, id)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT page, source = 'ai' FROM pages WHERE document_id = ?`, id)
	if err != nil {
		return err
	}
	read := map[int]bool{} // by stored page: whether the model read it
	for rows.Next() {
		var n int
		var ai bool
		if err := rows.Scan(&n, &ai); err != nil {
			_ = rows.Close()
			return err
		}
		read[n] = ai
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var missed []int
	for n := 1; n <= pages; n++ {
		ai, stored := read[n]
		partly := ai && slices.Contains(before, n)
		if partly || !ai && (!stored || slices.Contains(unread, n)) {
			missed = append(missed, n)
		}
	}
	return setMissedPages(ctx, tx, id, missed)
}

// indexStored rebuilds the document's search rows from the stored pages.
func (p *Pipeline) indexStored(ctx context.Context, tx *sql.Tx, id int64) error {
	return search.IndexEach(ctx, tx, id, eachPage(ctx, tx, "pages", id))
}

// eachPage gives the document's pages from table, in order. It reads one at a
// time: a long document's text is never held whole.
func eachPage(ctx context.Context, r search.DBTX, table string, id int64) iter.Seq2[search.PageText, error] {
	return func(yield func(search.PageText, error) bool) {
		var t search.PageText
		for {
			err := r.QueryRowContext(ctx, `SELECT page, text FROM `+table+` WHERE document_id = ? AND page > ? ORDER BY page LIMIT 1`, id, t.Page).Scan(&t.Page, &t.Text) //nolint:gosec // table names are fixed by the callers
			if errors.Is(err, sql.ErrNoRows) || !yield(t, err) || err != nil {
				return
			}
		}
	}
}

// hasText reports whether any page the document has in table is not blank.
func hasText(ctx context.Context, tx *sql.Tx, table string, id int64) (has bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE document_id = ? AND trim(text, char(9, 10, 13, 32)) <> '')`, id).Scan(&has) //nolint:gosec // table names are fixed by the callers
	return has, err
}

// fitted is text, for page n of the document in table, cut to the room that
// limits.MaxDocumentTextBytes leaves beside the other pages. A cut of the text
// the document holds is recorded on it.
func fitted(ctx context.Context, tx *sql.Tx, table string, id int64, n int, text string) (string, error) {
	var others int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(octet_length(text)), 0) FROM `+table+` WHERE document_id = ? AND page <> ?`, id, n).Scan(&others); err != nil { //nolint:gosec // table names are fixed by the callers
		return "", err
	}
	kept := textcheck.Cut(text, limits.MaxDocumentTextBytes-others)
	if len(kept) == len(text) {
		return kept, nil
	}
	if others < limits.MaxDocumentTextBytes {
		slog.Warn("a document's text was cut", "document", id, "page", n, "page_bytes", len(text), "page_kept", len(kept), "limit", limits.MaxDocumentTextBytes)
	}
	// A re-read's staged pages are judged when they take the old ones' place.
	if table == "pages" {
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET text_cut = 1 WHERE id = ?`, id); err != nil {
			return "", err
		}
	}
	return kept, nil
}
