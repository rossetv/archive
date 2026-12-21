package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/search"
)

// pageSource renders the pages of a stored file as JPEGs.
type pageSource struct {
	pages  int
	render func(ctx context.Context, n int) ([]byte, error)
	close  func()
}

// open returns the pages of the document's file, or a reason it cannot be
// read (and a nil source) when the file is beyond help.
func (p *Pipeline) open(ctx context.Context, d document) (src *pageSource, reason string, err error) {
	path, err := p.Files.Path(d.sha)
	if err != nil {
		return nil, "", fileProblem(err)
	}
	if strings.HasPrefix(d.mime, "image/") {
		head := make([]byte, 32)
		f, err := os.Open(path) // #nosec G304 -- the path comes from the content-addressed store
		if err != nil {
			return nil, "", fileProblem(err)
		}
		n, _ := io.ReadFull(f, head)
		_ = f.Close()
		kind, ok := imaging.Detect(head[:n])
		if !ok {
			return nil, "This kind of image is not supported", nil
		}
		data, _, _, err := imaging.ToJPEG(ctx, p.Heavy, path, kind)
		switch {
		case errors.Is(err, imaging.ErrTooLarge):
			return nil, "The image is too large", nil
		case errors.Is(err, imaging.ErrUnsupported):
			return nil, "This kind of image is not supported", nil
		case err != nil:
			return nil, "", fileProblem(err)
		}
		return &pageSource{pages: 1, close: func() {}, render: func(context.Context, int) ([]byte, error) { return data, nil }}, "", nil
	}
	doc, err := p.PDF.Open(ctx, path)
	switch {
	case errors.Is(err, pdf.ErrEncrypted):
		return nil, "Password protected", nil
	case errors.Is(err, pdf.ErrTooManyPages):
		return nil, "Too many pages", nil
	case errors.Is(err, pdf.ErrInvalid):
		return nil, "Could not be read as a PDF", nil
	case err != nil:
		return nil, "", err // the engine failing to start does not name the file
	}
	return &pageSource{
		pages: doc.Pages,
		close: func() { _ = doc.Close(context.WithoutCancel(ctx)) },
		render: func(ctx context.Context, n int) ([]byte, error) {
			data, _, _, err := doc.RenderPage(ctx, n)
			if err != nil {
				return nil, fileProblem(err)
			}
			return data, nil
		},
	}, "", nil
}

// ocr reads the pages the job names (all of them when it names none) with the
// reading model, a few page images per call. Pages are stored as each call
// returns, so a retry carries on from the pages already read; a re-read stages
// them as it goes and swaps them in together, so the old text stays until then.
func (p *Pipeline) ocr(ctx context.Context, job jobs.Job) error {
	d, ok, err := p.load(ctx, job.DocumentID)
	if err != nil || !ok {
		return err
	}
	var pl ocrPayload
	payloadOf(job, &pl)
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	c, err := p.client(ctx, cfg.OCR)
	if err != nil {
		return p.aiFailure(ctx, d.id, KindOCR, err)
	}
	if err := p.setStep(ctx, d.id, stepReading); err != nil {
		return err
	}
	src, reason, err := p.open(ctx, d)
	if err != nil {
		return err
	}
	if src == nil {
		return p.needsLook(ctx, d.id, reason, "")
	}
	defer src.close()

	have, err := p.readPages(ctx, d.id, pl.Replace)
	if err != nil {
		return err
	}
	todo := pl.Pages
	if len(todo) == 0 {
		for n := 1; n <= src.pages; n++ {
			todo = append(todo, n)
		}
	}
	var batch [][]byte
	var nums []int
	size := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		var texts []string
		err := p.withLimit(ctx, cfg.OCR.Provider, func() (err error) {
			texts, _, err = c.OCR(ctx, cfg.OCR.Model, batch)
			return err
		})
		if err != nil {
			return p.aiFailure(ctx, d.id, KindOCR, err)
		}
		err = p.DB.Write(ctx, func(tx *sql.Tx) error {
			if pl.Replace {
				return p.stage(ctx, tx, d.id, nums, texts)
			}
			return storeOCR(ctx, tx, d.id, nums, texts)
		})
		batch, nums, size = batch[:0], nums[:0], 0
		return err
	}
	for _, n := range todo {
		if n > src.pages || have[n] {
			continue
		}
		img, err := src.render(ctx, n)
		if err != nil {
			return err
		}
		if len(batch) > 0 && (len(batch) >= limits.OCRPagesPerCall || size+len(img) > limits.OCRBytesPerCall) {
			if err := flush(); err != nil {
				return err
			}
			if stop, err := p.stopped(ctx, d.id); err != nil || stop {
				return err
			}
		}
		batch, nums, size = append(batch, img), append(nums, n), size+len(img)
	}
	if err := flush(); err != nil {
		return err
	}
	if stop, err := p.stopped(ctx, d.id); err != nil || stop {
		return err
	}
	return p.finishOCR(ctx, d.id, pl.Replace)
}

// storeOCR writes the text the model read for the pages in nums.
func storeOCR(ctx context.Context, tx *sql.Tx, id int64, nums []int, texts []string) error {
	for i, n := range nums {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pages (document_id, page, text, source) VALUES (?, ?, ?, 'ai')
			ON CONFLICT (document_id, page) DO UPDATE SET text = excluded.text, source = 'ai'`, id, n, texts[i]); err != nil {
			return err
		}
	}
	return nil
}

// stopped reports whether a failed AI call already sent the document to
// needs-a-look, so the job must not go on. A failed read is an error, so the
// job is retried and never ends with the document still processing.
func (p *Pipeline) stopped(ctx context.Context, id int64) (bool, error) {
	var status string
	err := p.DB.R.QueryRowContext(ctx, `SELECT status FROM documents WHERE id = ?`, id).Scan(&status)
	if err != nil {
		return false, err
	}
	return status != "processing", nil
}

// readPages returns the pages already read: those the model stored, or on a
// re-read those staged so far.
func (p *Pipeline) readPages(ctx context.Context, id int64, staged bool) (map[int]bool, error) {
	q := `SELECT page FROM pages WHERE document_id = ? AND source = 'ai'`
	if staged {
		q = `SELECT page FROM reread_pages WHERE document_id = ?`
	}
	rows, err := p.DB.R.QueryContext(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	have := map[int]bool{}
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		have[n] = true
	}
	return have, rows.Err()
}

// stage holds the text of re-read pages back, and records that a re-read is
// pending, so a retry or a restart carries on after the last page staged.
func (p *Pipeline) stage(ctx context.Context, tx *sql.Tx, id int64, nums []int, texts []string) error {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO reread (document_id, started_at) VALUES (?, ?)`, id, p.Now().Unix()); err != nil {
		return err
	}
	for i, n := range nums {
		if _, err := tx.ExecContext(ctx, `INSERT INTO reread_pages (document_id, page, text) VALUES (?, ?, ?)
			ON CONFLICT (document_id, page) DO UPDATE SET text = excluded.text`, id, n, texts[i]); err != nil {
			return err
		}
	}
	return nil
}

// clearReread ends a re-read: the pending mark and the staged pages go.
func clearReread(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM reread_pages WHERE document_id = ?`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM reread WHERE document_id = ?`, id)
	return err
}

// finishOCR swaps in the pages a re-read staged, indexes the stored pages
// and queues classification, or asks for a look when the model found no text
// at all. A re-read that found none leaves the old pages as they were.
func (p *Pipeline) finishOCR(ctx context.Context, id int64, replace bool) error {
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		if replace {
			pt, err := stagedPages(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := clearReread(ctx, tx, id); err != nil {
				return err
			}
			nums := make([]int, len(pt))
			texts := make([]string, len(pt))
			blank := true
			for i, t := range pt {
				nums[i], texts[i] = t.Page, t.Text
				blank = blank && strings.TrimSpace(t.Text) == ""
			}
			if blank {
				return p.noText(ctx, tx, id)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE document_id = ? AND page NOT IN (SELECT value FROM json_each(?))`,
				id, intsJSON(nums)); err != nil {
				return err
			}
			if err := storeOCR(ctx, tx, id, nums, texts); err != nil {
				return err
			}
		}
		pt, err := storedPages(ctx, tx, id)
		if err != nil {
			return err
		}
		blank := true
		for _, t := range pt {
			blank = blank && strings.TrimSpace(t.Text) == ""
		}
		if err := search.IndexPages(ctx, tx, id, pt); err != nil {
			return err
		}
		if blank {
			return p.noText(ctx, tx, id)
		}
		return p.next(ctx, tx, id, KindClassify, nil)
	})
	if err == nil {
		p.Queue.Wake()
	}
	return err
}

func (p *Pipeline) noText(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'needs_look', step = ?, reason = ?, updated_at = ? WHERE id = ?`,
		fixRetry, "No text could be read", p.Now().Unix(), id)
	return err
}

func intsJSON(v []int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
