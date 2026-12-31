package pdf

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/rossetv/archive/internal/imaging"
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
	opCount     op = iota // the number of pages
	opText                // a page's text layer
	opHasImage            // whether images cover a page
	opRender              // a page as one picture
	opRead                // a page as pictures to read
	opView                // a page for the screen
	opLarge               // a page for the screen, zoomed
	opThumb               // the top of a page, small
	opFind                // where a text stands on a page
	opSizes               // every page's size
	opImageSize           // the size of the largest picture on a page
	opFits                // the number of pages, asked to try a password
	opUnlock              // a copy without the password
	opLook                // what a page shows
	opLookText            // the same without its picture
)

// ofDocument reports whether o is asked of a file and no page of it.
func (o op) ofDocument() bool {
	return o == opCount || o == opSizes || o == opFits || o == opUnlock
}

type request struct {
	Op   op
	Path string
	Page int
	Find string
	// Plain leaves what was added to the page out of it.
	Plain bool
	// Width, on a page for the screen, is how wide it is to be drawn.
	Width    int
	Password string
	out      *os.File // where opUnlock's copy goes, handed over beside the PDF
}

type answer struct {
	Pages         int
	Sizes         []Size
	Text          Text
	HasImage      bool
	Width, Height int        // of an image that comes alone
	Box           [4]float64 // x, y, width and height in fractions of the page
	Found         bool
	Look          Look
	Kind          int // the place in kinds of the error's kind, from 1
	Err           string
	images        [][]byte // JPEGs, which go beside the rest
}

// kinds are the errors that keep their identity on the way out of the child.
// The last that matches names an error, so each stands after what it wraps.
var kinds = []error{ErrEncrypted, ErrTooManyPages, ErrInvalid, ErrUnread, ErrFailed, errNotes, ErrLockStays, errShort}

func (a answer) image() []byte {
	if len(a.images) == 0 {
		return nil
	}
	return a.images[0]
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

// check refuses an answer to q that no sound child gives: its caller relies on
// the counts.
func (a answer) check(q request) error {
	ok, most := true, imaging.MaxPictureBytes
	switch q.Op {
	case opCount, opFits, opUnlock:
		ok = a.Pages >= 1 && a.Pages <= limits.MaxPages
	case opText:
		ok = len(a.Text.Kept) <= limits.MaxPageTextBytes
	case opSizes:
		ok = len(a.Sizes) == q.Page
	case opFind:
		for _, v := range a.Box {
			ok = ok && !math.IsNaN(v) && !math.IsInf(v, 0)
		}
	case opThumb:
		most = imaging.MaxThumbBytes
		fallthrough
	case opRender, opRead, opView, opLarge:
		if err := imaging.CheckPictures(a.images, most); err != nil {
			return fmt.Errorf("%w: %v", ErrFailed, err)
		}
	}
	if !ok {
		return fmt.Errorf("%w: %v", ErrFailed, imaging.ErrAnswer)
	}
	return nil
}

// child is a running copy of this program that does pdfium's work.
type child struct {
	in     *gob.Encoder
	out    io.Reader
	files  *os.File // hands it the PDFs, which it cannot open; nil in a test's stand-in
	end    func()   // ends the process at once, whatever it is doing
	broken bool     // it was ended, or can no longer be used
	lost   bool     // it ended by itself, without an answer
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
	ours, theirs, err := filePipe()
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{theirs}
	err = cmd.Start()
	_ = theirs.Close()
	if err != nil {
		_ = ours.Close()
		return nil, err
	}
	c := &child{in: gob.NewEncoder(in), out: out, files: ours, end: func() {
		_ = ours.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}}
	// It answers once unasked, when pdfium is loaded.
	stuck := time.AfterFunc(startWait, func() { _ = cmd.Process.Kill() })
	defer stuck.Stop()
	var ready answer
	if _, err = imaging.ReadAnswer(out, &ready); err == nil {
		err = ready.err()
	}
	if err != nil {
		c.end()
		return nil, err
	}
	return c, nil
}

// filePipe is a pair of sockets that carries open files to a child.
func filePipe() (ours, theirs *os.File, err error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, os.NewSyscallError("socketpair", err)
	}
	syscall.CloseOnExec(fds[0])
	syscall.CloseOnExec(fds[1])
	return os.NewFile(uintptr(fds[0]), "files"), os.NewFile(uintptr(fds[1]), "files"), nil
}

// giveFile sends f over a filePipe, for takeFile in the child. It never waits: a
// sound child has taken each file before it answers, so there is room.
func giveFile(to, f *os.File) error {
	fd := int(to.Fd())
	// Not MSG_DONTWAIT, which macOS passes over when sending.
	if err := syscall.SetNonblock(fd, true); err != nil {
		return os.NewSyscallError("setnonblock", err)
	}
	return os.NewSyscallError("sendmsg",
		syscall.Sendmsg(fd, []byte{0}, syscall.UnixRights(int(f.Fd())), nil, 0))
}

// takeFile is the child's side: the PDF of the request it just read.
func takeFile(path string) (*os.File, error) {
	rights := make([]byte, syscall.CmsgSpace(4))
	_, n, _, _, err := syscall.Recvmsg(3, make([]byte, 1), rights, 0)
	if err != nil {
		return nil, os.NewSyscallError("recvmsg", err)
	}
	msgs, err := syscall.ParseSocketControlMessage(rights[:n])
	if err != nil {
		return nil, err
	}
	if len(msgs) != 1 {
		return nil, errors.New("no file came with the request")
	}
	fds, err := syscall.ParseUnixRights(&msgs[0])
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fds[0]), path), nil
}

// ask waits for the answer to q. A page that takes too long, or that nobody
// waits for any more, costs the child its life.
func (c *child) ask(ctx context.Context, q request) (answer, error) {
	if c.files != nil {
		f, err := os.Open(q.Path)
		if err != nil {
			return answer{}, fmt.Errorf("%w: %v", ErrUnread, err)
		}
		err = giveFile(c.files, f)
		_ = f.Close()
		if err == nil && q.out != nil {
			err = giveFile(c.files, q.out)
		}
		if err != nil {
			c.lost, c.broken = true, true
			return answer{}, fmt.Errorf("%w: %v", errLost, err)
		}
	}
	type reply struct {
		answer
		err error
	}
	got := make(chan reply, 1)
	go func() {
		var r reply
		if r.err = c.in.Encode(q); r.err == nil {
			r.images, r.err = imaging.ReadAnswer(c.out, &r.answer)
		}
		got <- r
	}()
	limit := limits.PdfiumCallTime
	if q.Op == opUnlock {
		limit = limits.PdfiumUnlockTime
	}
	late := time.NewTimer(limit)
	defer late.Stop()
	gone := ctx.Done()
	for {
		select {
		case r := <-got:
			switch {
			case r.err == nil:
				r.Err = imaging.ErrText(r.Err)
				if r.err = r.answer.err(); r.err == nil {
					r.err = r.check(q)
				}
			case errors.Is(r.err, imaging.ErrAnswer):
				r.err = fmt.Errorf("%w: %v", ErrFailed, r.err)
			default:
				c.lost = true
				r.err = fmt.Errorf("%w: %v", errLost, r.err)
			}
			c.broken = errors.Is(r.err, ErrFailed)
			return r.answer, r.err
		case <-gone:
			gone = nil
			late.Reset(limits.PdfiumGoneTime)
		case <-late.C:
			c.broken = true
			c.end()
			<-got
			if ctx.Err() != nil {
				return answer{}, ctx.Err()
			}
			return answer{}, ErrTooSlow
		}
	}
}
