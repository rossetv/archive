package pipeline

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/semaphore"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/textcheck"
)

// maxDocumentPictures is how many page pictures of one document are sent to the
// AI until a person asks for it to be read again: twice the pages of the longest.
const maxDocumentPictures = 2 * limits.MaxPages

// maxEngineTime is how long the PDF engine may work on reading one document
// until a person asks for it to be read again. The slowest scans measured take
// 1.3 s a page and ordinary ones under 0.3 s, so 1,000 of either fit.
const maxEngineTime = 30 * time.Minute

// errSpent says that the document's pictures have all been sent, or that the
// PDF engine's time for it is used up.
var errSpent = errors.New("the document's limit of reading is reached")

// pictureRoom is how many bytes of page pictures are in memory at once. A batch
// takes limits.OCRBytesPerCall while it is drawn, and then only what it holds.
const pictureRoom = 12 * limits.OCRBytesPerCall

// decoders is how many jobs open or draw a stored file at once.
const decoders = 8

// callsPerDocument is how many reading calls of one document are out at once.
const callsPerDocument = 4

// pageCall is the outcome of one request for several pages.
type pageCall struct {
	pages []int
	imgs  [][]byte
	// release gives up the batch's place; it may be called twice.
	release  func()
	err      error
	panicked any
}

// sideBySide is the calls of one document that are out together. Each stores
// what it read by itself; the rest is dealt with by the job's own goroutine.
type sideBySide struct {
	done chan pageCall
	out  int
	// limit is how many may be out: one until the provider has taken a call of
	// this job, so that a model that is no use is asked once.
	limit int
	// started is closed once the call made last has a slot, or has ended.
	started chan struct{}
	ended   func(pageCall)
}

// collect waits for one call to end.
func (s *sideBySide) collect() {
	c := <-s.done
	s.out--
	s.ended(c)
}

// poll collects the calls that have ended already.
func (s *sideBySide) poll() {
	for len(s.done) > 0 {
		s.collect()
	}
}

// drain waits for every call still out.
func (s *sideBySide) drain() {
	for s.out > 0 {
		s.collect()
	}
}

// run makes call beside the others, when there is room for it. call says when
// it has its slot.
func (s *sideBySide) run(c pageCall, call func(started func()) error) {
	for s.out >= s.limit {
		s.collect()
	}
	started := make(chan struct{})
	s.started = started
	s.out++
	go func() {
		begun := sync.OnceFunc(func() { close(started) })
		defer func() {
			// Raised again on the job's goroutine, where the runner recovers it.
			c.panicked = recover()
			// A refused batch is kept, to be asked for again page by page.
			if !refusedPage(c.err) {
				c.imgs = nil
				c.release()
			}
			begun()
			s.done <- c
		}()
		c.err = call(begun)
	}()
}

// wait drains without looking at what came back, so that no call outlives its job.
func (s *sideBySide) wait() {
	for ; s.out > 0; s.out-- {
		c := <-s.done
		c.release()
	}
}

// awaitSlot waits until a call to provider could start, and takes nothing.
func (p *Pipeline) awaitSlot(ctx context.Context, provider string) error {
	if err := p.Limiter.Wait(ctx, provider); err != nil {
		return err
	}
	if err := p.Limiter.Acquire(ctx); err != nil {
		return err
	}
	p.Limiter.Release()
	return nil
}

// place is the room one batch of page pictures takes.
type place struct {
	room *semaphore.Weighted
	size int64
}

// tryPlace takes the room for one more batch, nil when there is none now.
func (p *Pipeline) tryPlace() *place {
	if !p.pictures.TryAcquire(limits.OCRBytesPerCall) {
		return nil
	}
	return &place{p.pictures, limits.OCRBytesPerCall}
}

// waitPlace waits for the room for one more batch. The caller must hold none, or
// it could wait for its own.
func (p *Pipeline) waitPlace(ctx context.Context) (*place, error) {
	if err := p.pictures.Acquire(ctx, limits.OCRBytesPerCall); err != nil {
		return nil, err
	}
	return &place{p.pictures, limits.OCRBytesPerCall}, nil
}

// keep gives back what a batch of size bytes does not need.
func (l *place) keep(size int) {
	if spare := l.size - int64(size); spare > 0 {
		l.size -= spare
		l.room.Release(spare)
	}
}

// release gives the room back; a second time does nothing.
func (l *place) release() {
	l.room.Release(l.size)
	l.size = 0
}

// countPictures counts n pictures about to be sent, and reports false when they
// are over the document's limit. Counted first, so a crash cannot forget them.
func (p *Pipeline) countPictures(ctx context.Context, id int64, n int) (ok bool, err error) {
	err = p.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE documents SET ai_pictures = ai_pictures + ?1 WHERE id = ?2 AND ai_pictures + ?1 <= ?3`,
			n, id, maxDocumentPictures)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		ok = rows == 1
		return err
	})
	return ok, err
}

// restartCounts starts the document's counts of pictures and of the engine's
// time over when a person has asked for it to be read again since they began; a
// job's retry has not.
func (p *Pipeline) restartCounts(ctx context.Context, id int64) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET ai_pictures = 0, engine_ms = 0, ai_pictures_since = h.id
			FROM (SELECT MAX(id) AS id FROM history WHERE document_id = ?1 AND field = 'reread'
				AND user_id IS NOT NULL AND via_claude = 0) h
			WHERE documents.id = ?1 AND h.id > ai_pictures_since`, id)
		return err
	})
}

// engineTime counts the PDF engine's work on reading a document, over all the
// jobs that read it.
type engineTime struct {
	p     *Pipeline
	id    int64
	doc   *pdf.Doc
	total time.Duration // as stored on the document
	saved time.Duration // the part of total that doc has worked
}

func (p *Pipeline) engineTime(ctx context.Context, id int64, doc *pdf.Doc) (*engineTime, error) {
	var ms int64
	err := p.DB.R.QueryRowContext(ctx, `SELECT engine_ms FROM documents WHERE id = ?`, id).Scan(&ms)
	return &engineTime{p: p, id: id, doc: doc, total: time.Duration(ms) * time.Millisecond}, err
}

// spent reports whether the document's time is used up. It stores the time every
// second of work, so that a crash forgets no more than the page it came at.
func (t *engineTime) spent(ctx context.Context) bool {
	if t.p.worked(t.doc)-t.saved >= time.Second {
		t.save(ctx)
	}
	return t.total+t.p.worked(t.doc)-t.saved >= maxEngineTime
}

// save stores the work not stored yet, on a job that is being stopped too.
func (t *engineTime) save(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	more := (t.p.worked(t.doc) - t.saved).Truncate(time.Millisecond)
	if more == 0 {
		return
	}
	err := t.p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET engine_ms = engine_ms + ? WHERE id = ?`, more.Milliseconds(), t.id)
		return err
	})
	if err != nil {
		slog.Warn("could not store the PDF engine's time", "document", t.id, "err", err)
		return
	}
	t.total, t.saved = t.total+more, t.saved+more
}

// pageSource renders the pages of a stored file as JPEGs, several for a tall
// page.
type pageSource struct {
	pages  int
	render func(ctx context.Context, n int) ([][]byte, error)
	close  func()
	// typed is the text a page carries in the file itself, "" when it has none.
	typed func(ctx context.Context, n int) string
}

// open returns the pages of the document's file, or a reason it cannot be
// read (and a nil source) when the file is beyond help.
func (p *Pipeline) open(ctx context.Context, d document) (src *pageSource, reason string, err error) {
	path, err := p.Files.Path(d.sha)
	if err != nil {
		return nil, "", fileProblem(err)
	}
	if err := p.decoding.Acquire(ctx, 1); err != nil {
		return nil, "", err
	}
	defer p.decoding.Release(1)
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
		var data [][]byte
		err = pdf.Photo(p.Files, d.sha, func() (err error) {
			data, err = imaging.PageJPEGs(ctx, p.Heavy, path, kind)
			return err
		})
		switch {
		case errors.Is(err, imaging.ErrTooHeavy): // also an ErrTooLarge
			return nil, "This picture takes too much memory to open. Save it as an ordinary JPEG (not progressive or CMYK) and add it again.", nil
		case errors.Is(err, imaging.ErrTooLarge):
			return nil, "This picture is too large. Take or save it under 25 megapixels (on an iPhone, turn off Resolution Control, or ProRAW & Resolution Control, in Settings, Camera, Formats) and add it again.", nil
		case errors.Is(err, imaging.ErrUnsupported):
			return nil, "This kind of image is not supported", nil
		case errors.Is(err, imaging.ErrHEIC):
			return nil, "This picture could not be read. Save it as a JPEG and add it again.", nil
		case errors.Is(err, imaging.ErrTooSlow):
			// Once more, in case the machine was busy.
			return nil, "", jobs.Limited(err, 2)
		case err != nil:
			return nil, "", fileProblem(err)
		}
		return &pageSource{pages: 1, close: func() {}, typed: func(context.Context, int) string { return "" }, render: func(context.Context, int) ([][]byte, error) { return data, nil }}, "", nil
	}
	doc, err := p.PDF.Open(ctx, path)
	switch {
	case errors.Is(err, pdf.ErrEncrypted):
		return nil, store.ReasonLocked, nil
	case errors.Is(err, pdf.ErrTooManyPages):
		return nil, "Too many pages", nil
	case errors.Is(err, pdf.ErrInvalid):
		return nil, "Could not be read as a PDF", nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, "This file could not be read", nil
	case errors.Is(err, pdf.ErrFailed), errors.Is(err, pdf.ErrUnread):
		return nil, "", fileProblem(err)
	case err != nil:
		return nil, "", err // the engine failing to start does not name the file
	}
	engine, err := p.engineTime(ctx, d.id, doc)
	if err != nil {
		return nil, "", err
	}
	return &pageSource{
		pages: doc.Pages,
		close: func() {
			engine.save(ctx)
			_ = doc.Close(context.WithoutCancel(ctx))
		},
		typed: func(ctx context.Context, n int) string {
			// A page whose text cannot be got has none stored either.
			if text, err := p.pageText(doc, ctx, n); err == nil && textcheck.Typed(text.Kept) {
				return text.Kept
			}
			return ""
		},
		render: func(ctx context.Context, n int) ([][]byte, error) {
			if engine.spent(ctx) {
				return nil, errSpent
			}
			if err := p.decoding.Acquire(ctx, 1); err != nil {
				return nil, err
			}
			defer p.decoding.Release(1)
			data, err := p.pageImages(doc, ctx, n)
			if err != nil {
				return nil, fileProblem(err)
			}
			return data, nil
		},
	}, "", nil
}

// ocr reads the pages the job names (all of them when it names none) with the
// reading model, a few page images per call and, once one has been taken, a few
// calls side by side. Pictures are counted in page order, and pages are stored
// as each call returns, so a retry carries on from the pages already read; a
// re-read stages them as it goes and swaps them in together, so the old text
// stays until then.
// A page that cannot be rendered or read is left without a row, unless no page
// of the document has text.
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
		return p.readingFailed(ctx, d.id, pl.Restore, err)
	}
	if err := p.setStep(ctx, d.id, stepReading); err != nil {
		return err
	}
	// held is set while the job has a place for the pages it draws next.
	var held *place
	defer func() {
		if held != nil {
			held.release()
		}
	}()
	// A photo's pictures are all made as it is opened.
	if strings.HasPrefix(d.mime, "image/") {
		if held, err = p.waitPlace(ctx); err != nil {
			return err
		}
	}
	src, reason, err := p.open(ctx, d)
	if err != nil {
		return err
	}
	if src == nil {
		return p.needsLook(ctx, d.id, reason, "")
	}
	defer src.close()

	if err := p.restartCounts(ctx, d.id); err != nil {
		return err
	}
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
	// refused counts the calls refused while nothing has been read at all.
	anyRead, refused := len(have) > 0, 0
	// spent stops the sending as giveUp does, without blaming the model.
	spent := false
	// reserve counts imgs against the document's limit, in the order they are
	// to be sent, and reports false when they are over it.
	reserve := func(imgs [][]byte) (bool, error) {
		return p.countPictures(ctx, d.id, len(imgs))
	}
	// send makes one request for imgs, which are counted already. newPage is
	// false for the later calls of a tall page: parking between them would lose
	// what was read of it, to be paid for again.
	send := func(imgs [][]byte, newPage bool, started func()) (texts []string, err error) {
		unpaid := true
		attempt := func() (err error) {
			started()
			// Asked before each page is begun: a long scan can be trashed half way.
			if newPage {
				if err := p.putOffTrashed(ctx, d.id); err != nil {
					return err
				}
			}
			again := ai.WithAskAgain(ctx, func() bool {
				ok, err := reserve(imgs)
				return ok && err == nil
			})
			texts, _, err = c.OCR(again, cfg.OCR.Model, imgs)
			_, unpaid = asksToWait(err)
			return err
		}
		// The paper is looked at for the Trash in attempt, where newPage allows it.
		err = p.reportCalls(ctx, d.id, cfg, cfg.OCR.Provider, c, func() error {
			return p.request(ctx, cfg.OCR.Provider, 0, attempt)
		})
		// Pictures the provider would not take are not paid for, and waiting
		// must not use up the paper's limit of them.
		if unpaid {
			if _, cerr := p.countPictures(context.WithoutCancel(ctx), d.id, -len(imgs)); cerr != nil {
				return texts, cerr
			}
		}
		return texts, err
	}
	calls := &sideBySide{done: make(chan pageCall, callsPerDocument), limit: 1}
	note := func(err error) {
		switch {
		case err == nil:
			anyRead, calls.limit = true, callsPerDocument
		case refusedPage(err):
			refused++
		}
	}
	// read sends imgs and waits for the answer.
	read := func(imgs [][]byte, newPage bool) ([]string, error) {
		if ok, err := reserve(imgs); err != nil {
			return nil, err
		} else if !ok {
			spent = true
			return nil, errSpent
		}
		texts, err := send(imgs, newPage, func() {})
		note(err)
		return texts, err
	}
	store := func(nums []int, texts []string) error {
		return p.DB.Write(ctx, func(tx *sql.Tx) error {
			table, put := "pages", storeOCR
			if pl.Replace {
				table, put = "reread_pages", p.stage
			}
			for i, n := range nums {
				text, err := fitted(ctx, tx, table, d.id, n, texts[i])
				if err != nil {
					return err
				}
				if err := put(ctx, tx, d.id, n, text); err != nil {
					return err
				}
			}
			// A reading that gets on has not been kept waiting.
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET payload = json_remove(payload, '$.waiting_since') WHERE id = ?`, job.ID)
			return err
		})
	}
	// A refused page is left out and the rest are still asked for, unless the
	// model turns out to be no use.
	var failure error
	giveUp, probed := false, false
	refuse := func(err error) {
		var e *ai.Error
		failure = err
		giveUp = giveUp || errors.As(err, &e) && e.NoModel
	}
	// After a few refusals with nothing read, the last page further on than after
	// is tried, then one midway: if both are refused too, no more is asked.
	probe := func(after int) error {
		if anyRead || probed || giveUp || spent || refused < 3 {
			return nil
		}
		first := slices.IndexFunc(todo, func(n int) bool { return n > after })
		refusals := 0
		for i := len(todo) - 1; first >= 0 && i >= first; i-- {
			n := todo[i]
			if n > src.pages {
				continue
			}
			imgs, err := src.render(ctx, n)
			if err != nil {
				continue
			}
			probed = true
			texts, err := read(imgs[:1], true)
			switch {
			case errors.Is(err, errSpent):
			case refusedPage(err):
				refuse(err)
				if refusals++; refusals == 1 && i > first && !giveUp {
					i = (first+i)/2 + 1
					continue
				}
				giveUp = true
			case err != nil:
				giveUp = true
				return p.readingFailed(ctx, d.id, pl.Restore, err)
			case len(imgs) == 1:
				have[n] = true
				return store([]int{n}, texts)
			}
			return nil
		}
		// No page was left to try midway.
		giveUp = giveUp || refusals > 0
		return nil
	}
	// readSliced reads one tall page, a few slices a call. What it can read is
	// kept, and the page stays missed while any slice is left out.
	readSliced := func(n int, imgs [][]byte) error {
		var parts []string
		most, newPage, partly := limits.OCRPagesPerCall, true, false
		for len(imgs) > 0 && !giveUp && !spent {
			k, size := 0, 0
			for k < len(imgs) && k < most && (k == 0 || size+len(imgs[k]) <= limits.OCRBytesPerCall) {
				size += len(imgs[k])
				k++
			}
			texts, err := read(imgs[:k], newPage)
			newPage = false
			if errors.Is(err, errSpent) {
				break
			}
			if refusedPage(err) {
				refuse(err)
				if err := probe(n); err != nil {
					return err
				}
				if k == 1 {
					imgs, partly = imgs[1:], true
				}
				// Refused or cut off with several slices: one at a time may get through.
				most = 1
				continue
			}
			if err != nil {
				return p.readingFailed(ctx, d.id, pl.Restore, err)
			}
			parts, imgs = append(parts, texts...), imgs[k:]
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		if !partly && len(imgs) == 0 {
			return store([]int{n}, []string{text})
		}
		// A re-read keeps the old text of a page it could not read whole.
		if text == "" || pl.Replace {
			return nil
		}
		typed := src.typed(ctx, n)
		return p.DB.Write(ctx, func(tx *sql.Tx) error { return storePartial(ctx, tx, d.id, n, text, typed) })
	}
	// The calls out side by side, what they refused and what else went wrong.
	var turnedDown []pageCall
	var failed error
	calls.ended = func(c pageCall) {
		if c.panicked != nil {
			panic(c.panicked)
		}
		note(c.err)
		switch {
		case c.err == nil:
			for _, n := range c.pages {
				have[n] = true
			}
		case refusedPage(c.err):
			turnedDown = append(turnedDown, c)
		case failed == nil:
			failed = c.err
		}
	}
	defer calls.wait()
	// alone asks again for the pages of a refused call: one page may be what was
	// refused.
	alone := func(refusedCall pageCall) error {
		imgs, pages := refusedCall.imgs, refusedCall.pages
		refuse(refusedCall.err)
		last := pages[len(pages)-1]
		if err := probe(last); err != nil {
			return err
		}
		for i := 0; len(imgs) > 1 && !giveUp && !spent && i < len(imgs); i++ {
			if have[pages[i]] {
				continue
			}
			texts, err := read(imgs[i:i+1], true)
			switch {
			case errors.Is(err, errSpent):
				return nil
			case refusedPage(err):
				refuse(err)
				if err := probe(last); err != nil {
					return err
				}
				continue
			case err != nil:
				return p.readingFailed(ctx, d.id, pl.Restore, err)
			}
			if err := store(pages[i:i+1], texts); err != nil {
				return err
			}
		}
		return nil
	}
	// settle deals with what has come back. A refusal or a failure, and all,
	// waits for every call out first. end says the job goes no further.
	settle := func(all bool) (end bool, err error) {
		calls.poll()
		if !all && failed == nil && len(turnedDown) == 0 {
			return false, nil
		}
		calls.drain()
		if failed != nil {
			return true, p.readingFailed(ctx, d.id, pl.Restore, failed)
		}
		slices.SortFunc(turnedDown, func(a, b pageCall) int { return a.pages[0] - b.pages[0] })
		for _, c := range turnedDown {
			err := alone(c)
			c.release()
			if err != nil {
				return true, err
			}
			if stop, err := p.stopped(ctx, d.id); err != nil || stop {
				return true, err
			}
		}
		turnedDown = nil
		return false, nil
	}
	var batch [][]byte
	var nums []int
	size := 0
	// wait holds the drawing back until what is drawn next could be sent.
	wait := true
	defer func() {
		for _, c := range turnedDown {
			c.release()
		}
	}()
	// takePlace takes a place in the room all jobs share. end says the job goes
	// no further.
	takePlace := func() (end bool, err error) {
		if held != nil {
			return false, nil
		}
		if held = p.tryPlace(); held != nil {
			return false, nil
		}
		// Waiting with a batch of its own out, a job could wait for itself.
		if end, err := settle(true); end || err != nil {
			return end, err
		}
		held, err = p.waitPlace(ctx)
		return err != nil, err
	}
	flush := func() (end bool, err error) {
		if len(batch) == 0 {
			return false, nil
		}
		held.keep(size)
		c := pageCall{pages: nums, imgs: batch, release: held.release}
		batch, nums, size, wait, held = nil, nil, 0, true, nil
		ok, err := reserve(c.imgs)
		if err != nil || !ok {
			c.release()
		}
		if err != nil {
			return true, p.readingFailed(ctx, d.id, pl.Restore, err)
		}
		if !ok {
			// Earlier pages refused are asked for again before the reading ends.
			end, err = settle(true)
			spent = true
			return end, err
		}
		calls.run(c, func(started func()) error {
			texts, err := send(c.imgs, true, started)
			if err != nil {
				return err
			}
			return store(c.pages, texts)
		})
		return false, nil
	}
	var renderErr, later error
	for _, n := range todo {
		if giveUp || spent {
			break
		}
		if n > src.pages || have[n] {
			continue
		}
		if wait {
			for calls.out >= calls.limit {
				calls.collect()
			}
			if calls.started != nil {
				<-calls.started
			}
			if end, err := takePlace(); end || err != nil {
				return err
			}
			if err := p.awaitSlot(ctx, cfg.OCR.Provider); err != nil {
				failed = cmp.Or(failed, err)
			}
			if end, err := settle(false); end || err != nil {
				return err
			}
			if stop, err := p.stopped(ctx, d.id); err != nil || stop {
				return err
			}
			wait = false
		}
		// Asking again for refused pages may have ended the reading, or read this one.
		if giveUp || spent {
			break
		}
		if have[n] {
			continue
		}
		imgs, err := src.render(ctx, n)
		if errors.Is(err, errSpent) {
			// The pages drawn before it are still read.
			if end, err := flush(); end || err != nil {
				return err
			}
			if end, err := settle(true); end || err != nil {
				return err
			}
			spent = true
			break
		}
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, pdf.ErrClosed) {
				return err
			}
			slog.Warn("could not render a page", "document", d.id, "page", n, "err", err)
			renderErr = err
			if mayPass(err, job) {
				later = err
			}
			continue
		}
		total := 0
		for _, img := range imgs {
			total += len(img)
		}
		if len(batch) > 0 && (len(imgs) > 1 || size+total > limits.OCRBytesPerCall) {
			if end, err := flush(); end || err != nil {
				return err
			}
		}
		if end, err := takePlace(); end || err != nil {
			return err
		}
		// Waiting for it may have ended the reading, or read this page.
		if giveUp || spent {
			break
		}
		if have[n] {
			continue
		}
		if len(imgs) == 1 {
			batch, nums, size = append(batch, imgs[0]), append(nums, n), size+total
			// A full call goes at once, before another page is drawn.
			if len(batch) == limits.OCRPagesPerCall {
				if end, err := flush(); end || err != nil {
					return err
				}
			}
			continue
		}
		// A tall page has calls of its own, after those of the pages before it.
		if end, err := settle(true); end || err != nil {
			return err
		}
		if giveUp || spent {
			break
		}
		// The page tried ahead of its turn is this one.
		if have[n] {
			continue
		}
		// A tall page's slices are one batch.
		wait = true
		err = readSliced(n, imgs)
		held.release()
		held = nil
		if err != nil {
			return err
		}
		if stop, err := p.stopped(ctx, d.id); err != nil || stop {
			return err
		}
	}
	if !giveUp && !spent {
		if end, err := flush(); end || err != nil {
			return err
		}
	}
	if end, err := settle(true); end || err != nil {
		return err
	}
	if stop, err := p.stopped(ctx, d.id); err != nil || stop {
		return err
	}
	// The pages read so far are stored: the next try asks only for the rest.
	if later != nil && !giveUp && !spent {
		return later
	}
	text, err := p.countPages(ctx, d.id, pl.Replace)
	if err != nil {
		return err
	}
	replace := pl.Replace
	// The old text of a page not read again would otherwise pass for the new.
	if spent && replace {
		if err := p.missUnread(ctx, d.id, todo, src.pages); err != nil {
			return err
		}
	}
	// Stopped before anything was read again: the old text stands.
	if text == 0 && spent && replace {
		if err := p.DB.Write(ctx, func(tx *sql.Tx) error { return clearReread(ctx, tx, d.id) }); err != nil {
			return err
		}
		replace = false
		if text, err = p.countPages(ctx, d.id, false); err != nil {
			return err
		}
	}
	if text == 0 {
		if failure != nil {
			return p.readingFailed(ctx, d.id, pl.Restore, failure)
		}
		if renderErr != nil && !spent {
			return renderErr
		}
	}
	return p.finishOCR(ctx, d.id, replace, classifyPayload{GaveUp: giveUp}, pl.Restore)
}

// missUnread counts as missed every page of todo, up to the file's last, that a
// re-read has not staged.
func (p *Pipeline) missUnread(ctx context.Context, id int64, todo []int, pages int) error {
	staged, err := p.readPages(ctx, id, true)
	if err != nil {
		return err
	}
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		missed, err := missedPages(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, n := range todo {
			if n <= pages && !staged[n] {
				missed = append(missed, n)
			}
		}
		slices.Sort(missed)
		return setMissedPages(ctx, tx, id, slices.Compact(missed))
	})
}

// refusedPage reports whether the AI call failed on what it was sent, so that
// sending other pages may still work.
func refusedPage(err error) bool {
	var e *ai.Error
	return errors.As(err, &e) && e.Kind == ai.Permanent
}

// countPages counts the pages with stored text, or on a re-read staged text.
func (p *Pipeline) countPages(ctx context.Context, id int64, staged bool) (n int, err error) {
	table := "pages"
	if staged {
		table = "reread_pages"
	}
	err = p.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE document_id = ? AND trim(text, char(9, 10, 13, 32)) <> ''`, id).Scan(&n) //nolint:gosec // fixed table names
	return n, err
}

// storeOCR writes the text the model read for page n, which is then no longer
// missed. A blank reading leaves the text a page already has.
func storeOCR(ctx context.Context, tx *sql.Tx, id int64, n int, text string) error {
	missed, err := missedPages(ctx, tx, id)
	if err != nil {
		return err
	}
	missed = slices.DeleteFunc(missed, func(m int) bool { return m == n })
	if err := setMissedPages(ctx, tx, id, missed); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pages (document_id, page, text, source) VALUES (?, ?, ?, 'ai')
		ON CONFLICT (document_id, page) DO UPDATE SET source = 'ai', text = CASE
			WHEN trim(excluded.text, char(9, 10, 13, 32)) = '' THEN pages.text
			ELSE excluded.text END`, id, n, text)
	return err
}

// storePartial writes what was read of a page that stays missed, ahead of the
// typed text the file has for it.
func storePartial(ctx context.Context, tx *sql.Tx, id int64, n int, text, typed string) error {
	missed, err := missedPages(ctx, tx, id)
	if err != nil {
		return err
	}
	if !slices.Contains(missed, n) {
		missed = append(missed, n)
		slices.Sort(missed)
	}
	if err := setMissedPages(ctx, tx, id, missed); err != nil {
		return err
	}
	if typed != "" {
		text += "\n" + typed
	}
	if text, err = fitted(ctx, tx, "pages", id, n, text); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pages (document_id, page, text, source) VALUES (?, ?, ?, 'ai')
		ON CONFLICT (document_id, page) DO UPDATE SET source = 'ai', text = excluded.text`, id, n, text)
	return err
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

// readPages returns the pages already read: those the model stored whole, or on
// a re-read those staged so far.
func (p *Pipeline) readPages(ctx context.Context, id int64, staged bool) (map[int]bool, error) {
	q := `SELECT g.page FROM pages g JOIN documents d ON d.id = g.document_id WHERE d.id = ? AND g.source = 'ai'
		AND g.page NOT IN (SELECT value FROM json_each(d.missed_pages))`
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

// stage holds the text of a re-read page back, and records that a re-read is
// pending, so a retry or a restart carries on after the last page staged.
func (p *Pipeline) stage(ctx context.Context, tx *sql.Tx, id int64, n int, text string) error {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO reread (document_id, started_at) VALUES (?, ?)`, id, p.Now().Unix()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO reread_pages (document_id, page, text) VALUES (?, ?, ?)
		ON CONFLICT (document_id, page) DO UPDATE SET text = excluded.text`, id, n, text)
	return err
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
func (p *Pipeline) finishOCR(ctx context.Context, id int64, replace bool, then classifyPayload, was *filed) error {
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		if replace {
			read, err := hasText(ctx, tx, "reread_pages", id)
			if err != nil {
				return err
			}
			if !read {
				if err := clearReread(ctx, tx, id); err != nil {
					return err
				}
				if was != nil {
					if restored, err := p.restoreIfNothingRead(ctx, tx, id, was, true, false); err != nil || restored {
						return err
					}
				}
				return p.noText(ctx, tx, id)
			}
			// A page the re-read could not read keeps its old text.
			if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE document_id = ? AND page > (SELECT pages FROM documents WHERE id = ?)`,
				id, id); err != nil {
				return err
			}
			for t, err := range eachPage(ctx, tx, "reread_pages", id) {
				if err != nil {
					return err
				}
				if err := storeOCR(ctx, tx, id, t.Page, t.Text); err != nil {
					return err
				}
			}
			// All the text is new, so it alone says whether it fills what is kept: a
			// cut leaves less room than one character can need.
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET text_cut = (SELECT COALESCE(SUM(octet_length(text)), 0)
				FROM pages WHERE document_id = ?1) > ?2 WHERE id = ?1`, id, limits.MaxDocumentTextBytes-utf8.UTFMax); err != nil {
				return err
			}
			if err := clearReread(ctx, tx, id); err != nil {
				return err
			}
			if err := missUnstored(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := p.indexStored(ctx, tx, id); err != nil {
			return err
		}
		if was != nil {
			if restored, err := p.restoreIfNothingRead(ctx, tx, id, was, true, false); err != nil || restored {
				return err
			}
		}
		if read, err := hasText(ctx, tx, "pages", id); err != nil {
			return err
		} else if !read {
			return p.noText(ctx, tx, id)
		}
		return p.next(ctx, tx, id, KindClassify, then)
	})
	if err == nil {
		p.Queue.Wake()
	}
	return err
}

// missUnstored counts as missed every page a re-read left with no text at all,
// and drops any beyond the end of the file.
func missUnstored(ctx context.Context, tx *sql.Tx, id int64) error {
	var pages int
	if err := tx.QueryRowContext(ctx, `SELECT pages FROM documents WHERE id = ?`, id).Scan(&pages); err != nil {
		return err
	}
	missed, err := missedPages(ctx, tx, id)
	if err != nil {
		return err
	}
	stored := make([]bool, pages+1)
	rows, err := tx.QueryContext(ctx, `SELECT page FROM pages WHERE document_id = ? AND page BETWEEN 1 AND ?`, id, pages)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return err
		}
		stored[n] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for n := 1; n <= pages; n++ {
		if !stored[n] {
			missed = append(missed, n)
		}
	}
	slices.Sort(missed)
	missed = slices.DeleteFunc(slices.Compact(missed), func(n int) bool { return n > pages })
	return setMissedPages(ctx, tx, id, missed)
}

func (p *Pipeline) noText(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'needs_look', step = ?, reason = ?, updated_at = ? WHERE id = ?`,
		fixRetry, "No text could be read", p.Now().Unix(), id)
	return err
}
