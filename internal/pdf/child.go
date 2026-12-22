package pdf

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/limits"
)

// childEnv, when set, makes the program do pdfium's work and nothing else. It
// holds the folder of the compiled module.
const childEnv = "ARCHIVE_PDFIUM_CHILD"

// startWait covers compiling pdfium on a slow machine, the first time only.
const startWait = 2 * time.Minute

// op is what a request asks for.
type op int

const (
	opCount    op = iota // the number of pages
	opText               // a page's text layer
	opHasImage           // whether images cover a page
	opRender             // a page as one picture
	opRead               // a page as pictures to read
	opView               // a page for the screen
	opLarge              // a page for the screen, zoomed
	opThumb              // the top of a page, small
)

type request struct {
	Op   op
	Path string
	Page int
}

type answer struct {
	Pages         int
	Text          string
	HasImage      bool
	Images        [][]byte // JPEGs
	Width, Height int      // of an image that comes alone
	Kind          int      // the place in kinds of the error's kind, from 1
	Err           string
}

// kinds are the errors that keep their identity on the way out of the child.
var kinds = []error{ErrEncrypted, ErrTooManyPages, ErrInvalid, ErrFailed}

func (a answer) image() []byte {
	if len(a.Images) == 0 {
		return nil
	}
	return a.Images[0]
}

func (a *answer) setErr(err error) {
	a.Err = err.Error()
	for i, k := range kinds {
		if errors.Is(err, k) {
			a.Kind = i + 1
		}
	}
}

func (a answer) err() error {
	switch {
	case a.Kind > 0 && a.Kind <= len(kinds):
		k := kinds[a.Kind-1]
		return fmt.Errorf("%w%s", k, strings.TrimPrefix(a.Err, k.Error()))
	case a.Err != "":
		return errors.New(a.Err)
	}
	return nil
}

// child is a running copy of this program that does pdfium's work.
type child struct {
	cmd    *exec.Cmd
	in     *gob.Encoder
	out    *gob.Decoder
	broken bool // it was killed, or can no longer be used
}

func startChild(cacheDir string) (*child, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe) // #nosec G204 -- this program itself
	cmd.Env = []string{childEnv + "=" + cacheDir}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &child{cmd: cmd, in: gob.NewEncoder(in), out: gob.NewDecoder(out)}
	// It answers once unasked, when pdfium is loaded.
	stuck := time.AfterFunc(startWait, func() { _ = cmd.Process.Kill() })
	defer stuck.Stop()
	var ready answer
	if err = c.out.Decode(&ready); err == nil {
		err = ready.err()
	}
	if err != nil {
		c.kill()
		return nil, err
	}
	return c, nil
}

// kill ends the process at once, whatever it is doing, and its memory with it.
func (c *child) kill() {
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
}

// ask waits for the answer to q. A page that takes too long, or that nobody
// waits for any more, costs the child its life.
func (c *child) ask(ctx context.Context, q request) (answer, error) {
	type reply struct {
		answer
		err error
	}
	got := make(chan reply, 1)
	go func() {
		var r reply
		if r.err = c.in.Encode(q); r.err == nil {
			r.err = c.out.Decode(&r.answer)
		}
		got <- r
	}()
	late := time.NewTimer(limits.PdfiumCallTime)
	defer late.Stop()
	gone := ctx.Done()
	for {
		select {
		case r := <-got:
			if r.err == nil {
				r.err = r.answer.err()
			} else if errors.Is(r.err, io.EOF) {
				r.err = fmt.Errorf("%w: its process ended", ErrFailed)
			} else {
				r.err = fmt.Errorf("%w: %v", ErrFailed, r.err)
			}
			c.broken = errors.Is(r.err, ErrFailed)
			return r.answer, r.err
		case <-gone:
			gone = nil
			late.Reset(limits.PdfiumGoneTime)
		case <-late.C:
			c.broken = true
			_ = c.cmd.Process.Kill()
			<-got
			if ctx.Err() != nil {
				return answer{}, ctx.Err()
			}
			return answer{}, ErrTooSlow
		}
	}
}
