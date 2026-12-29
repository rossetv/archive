package pipeline

import (
	"fmt"
	"strings"
	"testing"
)

func TestEveryPageThatFitsReachesTheModelAndSoDoTheNextOnesOfALongerPaper(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		pages, size int
		last        int // the last of the middle pages sent
	}{
		"all fit":           {10, 100, 8},
		"more than fit":     {40, 2000, 10},
		"hundreds of pages": {300, 100, 238},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 1)
			id := e.file(t, "A letter")
			e.exec(t, `DELETE FROM pages WHERE document_id = ?`, id)
			for i := 1; i <= c.pages; i++ {
				e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, ?, ?, 'layer')`,
					id, i, fmt.Sprintf("p%04d ", i)+strings.Repeat("x", c.size-6))
			}
			e.rerun(t, id, "classify")
			e.jobsIdle(t)
			body := e.lastBody()
			for _, page := range []int{1, c.last, c.pages} {
				if !strings.Contains(body, fmt.Sprintf("p%04d ", page)) {
					t.Errorf("page %d was not sent", page)
				}
			}
			if c.last < c.pages-2 && strings.Contains(body, fmt.Sprintf("p%04d ", c.last+1)) {
				t.Errorf("page %d was sent", c.last+1)
			}
		})
	}
}
