package pipeline

// Origin: whether a document was born digital or scanned from paper, told from
// the file itself. No AI is asked.

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/textcheck"
)

const originKey = "origin"

// stampChars is what a stamp or a page number put on a scan can amount to. A
// page under a picture with less is paper; a short receipt's text layer holds
// more, and makes it digital.
const stampChars = 60

// digital opens the file of d and says whether it was born digital. A locked or
// broken file is not known.
func (p *Pipeline) digital(ctx context.Context, d document) (digital, known bool, err error) {
	if strings.HasPrefix(d.mime, "image/") {
		return false, true, nil
	}
	path, err := p.Files.Path(d.sha)
	if err != nil {
		return false, false, err
	}
	if err := p.decoding.Acquire(ctx, 1); err != nil {
		return false, false, err
	}
	defer p.decoding.Release(1)
	doc, err := p.PDF.Open(ctx, path)
	switch {
	case errors.Is(err, pdf.ErrEncrypted), errors.Is(err, pdf.ErrTooManyPages), errors.Is(err, pdf.ErrInvalid), errors.Is(err, fs.ErrNotExist):
		return false, false, nil
	case err != nil:
		return false, false, err
	}
	defer func() { _ = doc.Close(context.WithoutCancel(ctx)) }()
	return p.digitalPages(ctx, doc, func(n int) (string, error) {
		t, err := doc.OwnText(ctx, n)
		return t.Kept, err
	})
}

// digitalPages judges an open PDF by each page's own text, without what was
// added to it. One page made on a computer makes the file
// digital. A picture of paper with no real text on it is a scanned page, and a
// page with neither text nor picture says nothing. A file whose pages are all
// scanned is scanned, and one that says nothing is digital.
func (p *Pipeline) digitalPages(ctx context.Context, doc *pdf.Doc, text func(n int) (string, error)) (digital, known bool, err error) {
	paper := false
	for n := 1; n <= doc.Pages; n++ {
		t, err := text(n)
		if err == nil {
			if ok, _ := textcheck.Usable([]string{t}); ok && utf8.RuneCountInString(strings.Join(strings.Fields(t), "")) >= stampChars {
				return true, true, nil
			}
		}
		var picture bool
		if err == nil {
			picture, err = p.hasImage(doc, ctx, n)
		}
		switch {
		case ctx.Err() != nil:
			return false, false, ctx.Err()
		case errors.Is(err, pdf.ErrClosed):
			return false, false, err
		case err != nil:
			return false, false, nil
		case picture:
			paper = true
		case strings.TrimSpace(t) != "":
			return true, true, nil
		}
	}
	return !paper, true, nil
}

// originWanted reports whether Origin is on and the document has none, neither
// found nor set by hand, so that the file is worth looking at.
func (p *Pipeline) originWanted(ctx context.Context, id int64) (bool, error) {
	set, err := attributes.Load(ctx, p.DB.R)
	if err != nil {
		return false, err
	}
	a, ok := set.ByKey(originKey)
	if !ok || !a.On() {
		return false, nil
	}
	_, wanted, err := wants(ctx, p.DB.R, a, id)
	return wanted, err
}

// noteOrigin stores what a look at the file found, while the document is being
// read.
func (p *Pipeline) noteOrigin(ctx context.Context, id int64, digital bool) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		a := &applier{p: p, ctx: ctx, tx: tx, id: id, now: p.Now().Unix()}
		if err := a.setOrigin(digital); err != nil || !a.wrote {
			return err
		}
		return store.Reindex(ctx, tx, []int64{id})
	})
}

// lookAtOrigin is noteOrigin for a caller that has not opened the file. A file
// that cannot be looked at just now leaves Origin empty: it never fails filing.
func (p *Pipeline) lookAtOrigin(ctx context.Context, d document) (digital, known bool, err error) {
	wanted, err := p.originWanted(ctx, d.id)
	if err != nil || !wanted {
		return false, false, err
	}
	digital, known, err = p.digital(ctx, d)
	if err != nil {
		slog.Warn("could not tell whether a file is digital or scanned", "document", d.id, "err", err)
	}
	return digital, known, ctx.Err()
}

// setOrigin gives the document its Origin where the attribute is on and applies,
// the document has none and nobody set it by hand.
func (a *applier) setOrigin(digital bool) error {
	set, err := attributes.Load(a.ctx, a.tx)
	if err != nil {
		return err
	}
	x, ok := set.ByKey(originKey)
	if !ok || !x.On() {
		return nil
	}
	collection, wanted, err := wants(a.ctx, a.tx, x, a.id)
	if err != nil || !wanted || !x.Applies(collection) {
		return err
	}
	value, err := attributes.OriginValue(a.ctx, a.tx, digital)
	if err != nil {
		return err
	}
	name, err := a.name(x.Source().Values, sql.NullInt64{Int64: value, Valid: true})
	if err != nil {
		return err
	}
	return a.setNames(x, []string{name})
}
