package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/store"
)

func TestADocumentSaysWhenItHasMoreTextThanIsKept(t *testing.T) {
	t.Parallel()
	long := func(size int) pdf.Text {
		s := strings.Repeat("electricity ", size/12+1)[:size]
		return pdf.Text{Kept: s, Size: size}
	}
	for name, c := range map[string]struct {
		pages []string
		typed int // bytes of each typed page
		want  bool
	}{
		"its typed pages hold more":    {[]string{billText, billText}, limits.MaxDocumentTextBytes/2 + 1, true},
		"a scanned page finds no room": {[]string{billText, scanPage}, limits.MaxDocumentTextBytes - 10, true},
		"all of it fits":               {[]string{billText, scanPage}, 100, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			e.p.pageText = func(_ *pdf.Doc, _ context.Context, n int) (pdf.Text, error) {
				if c.pages[n-1] == scanPage {
					return pdf.Text{}, nil
				}
				return long(c.typed), nil
			}
			e.p.hasImage = func(_ *pdf.Doc, _ context.Context, n int) (bool, error) { return c.pages[n-1] == scanPage, nil }
			id := e.upload(t, "scan.pdf", mixedPDF(c.pages...))
			e.status(t, id, "ready")
			e.jobsIdle(t)
			says := func() bool {
				t.Helper()
				d, err := store.New(e.db).Get(context.Background(), e.alex, id)
				if err != nil {
					t.Fatal(err)
				}
				return d.TextCut
			}
			if got := says(); got != c.want {
				t.Fatalf("cut %v, want %v", got, c.want)
			}
			// A re-read replaces all the text, so it says afresh.
			for _, read := range []struct {
				text string
				want bool
			}{{"", false}, {long(limits.MaxDocumentTextBytes/2 + 1).Kept, true}} {
				e.fake.mu.Lock()
				e.fake.ocrText = read.text
				e.fake.mu.Unlock()
				if _, _, err := e.p.Rerun(context.Background(), e.alex, []int64{id}, "text", 1); err != nil {
					t.Fatal(err)
				}
				e.status(t, id, "ready")
				e.jobsIdle(t)
				if got := says(); got != read.want {
					t.Errorf("after a re-read of %d bytes a page: cut %v, want %v", len(read.text), got, read.want)
				}
			}
		})
	}
}

func TestAPageWithMoreTextThanIsKeptOfOneSaysSo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	e.p.pageText = func(_ *pdf.Doc, _ context.Context, _ int) (pdf.Text, error) {
		return pdf.Text{Kept: billText, Size: limits.MaxPageTextBytes + 1}, nil
	}
	id := e.upload(t, "long.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT text_cut FROM documents WHERE id = ?`, id); got != "1" {
		t.Errorf("text_cut %s, want 1", got)
	}
}

func TestThePageWhoseTextFindsNoRoomIsNotLeftToBeRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	// The first two pages fill what is kept exactly, so the third has no room.
	half := strings.Repeat("electricity ", limits.MaxDocumentTextBytes/24+1)[:limits.MaxDocumentTextBytes/2]
	e.p.pageText = func(_ *pdf.Doc, _ context.Context, n int) (pdf.Text, error) {
		s := half
		if n > 2 {
			s = billText
		}
		return pdf.Text{Kept: s, Size: len(s)}, nil
	}
	// The third is a scan that came with its text, so it has a picture too.
	e.p.hasImage = func(_ *pdf.Doc, _ context.Context, n int) (bool, error) { return n == 3, nil }
	id := e.upload(t, "book.pdf", mixedPDF(billText, billText, billText, billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT missed_pages FROM documents WHERE id = ?`, id); got != "[]" {
		t.Errorf("pages left to be read: %s", got)
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if len(e.fake.ocrCalls) != 0 {
		t.Errorf("pages were sent to be read: %v", e.fake.ocrCalls)
	}
}
