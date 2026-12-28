package imaging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/sandbox"
)

// Photos are decoded by a copy of this program, one for each, which is ended
// when it runs past limits.PhotoDecodeTime: a decoder cannot be stopped midway.

// childEnv, when set, makes the program do one photo's work and nothing else.
// It holds the job and the kind of the photo.
const childEnv = "ARCHIVE_PHOTO_CHILD"

// job is what a child is to make of its photo.
type job string

const (
	jobPage  job = "page"  // one JPEG
	jobRead  job = "read"  // pictures to read
	jobView  job = "view"  // for the screen
	jobZoom  job = "zoom"  // for the screen, zoomed
	jobThumb job = "thumb" // the top, small
	jobSize  job = "size"  // no picture, only its size
)

// jobWidth, followed by the width, is for the screen at that width.
const jobWidth = "width="

// jobFit, followed by the longest side and the most bytes, is for another app.
const jobFit = "fit="

type answer struct {
	Width, Height int // of an image that comes alone, or of the photo for jobSize
	Kind          int // the place in kinds of the error's kind, from 1
	Err           string
	images        [][]byte // JPEGs, which go beside the rest
}

// kinds are the errors that keep their identity on the way out of the child,
// each after the ones it wraps.
var kinds = []error{ErrTooLarge, ErrUnsupported, ErrBroken, ErrHEIC, ErrTooHeavy}

func (a answer) image() []byte {
	if len(a.images) == 0 {
		return nil
	}
	return a.images[0]
}

func (a answer) err() error {
	switch {
	case a.Kind > 0 && a.Kind <= len(kinds):
		if k := kinds[a.Kind-1]; k.Error() == a.Err {
			return k
		}
		return childError{a.Err, kinds[a.Kind-1]}
	case a.Err != "":
		return errors.New(a.Err)
	}
	return nil
}

// childError reads as it did in the child, and is of its kind here too.
type childError struct {
	text string
	kind error
}

func (e childError) Error() string { return e.text }
func (e childError) Unwrap() error { return e.kind }

// An init, so that every program with this package can be its own child, the
// test binaries among them.
func init() {
	if spec, ok := os.LookupEnv(childEnv); ok {
		work(spec)
		os.Exit(0)
	}
}

// work is the child's side: it does one job on the photo it is handed as file 3.
func work(spec string) {
	sandbox.Enter()
	// The parent holds this open for as long as it lives.
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(1)
	}()
	var j job
	var kind Kind
	_, _ = fmt.Sscan(spec, (*string)(&j), (*string)(&kind))
	a, err := render(os.NewFile(3, "photo"), kind, j)
	if err != nil {
		a = answer{Err: err.Error()}
		for i, k := range kinds {
			if errors.Is(err, k) {
				a.Kind = i + 1
			}
		}
	}
	// A parent that cannot be answered sees the process end without one.
	_ = SendAnswer(os.Stdout, a, a.images)
}

// What runs as a photo's child and for how long; a test has a frozen stand-in
// and a short limit.
var (
	program   = os.Executable
	photoTime = limits.PhotoDecodeTime
)

// ask has a child do j on the photo f.
func ask(ctx context.Context, f *os.File, kind Kind, j job) (answer, error) {
	exe, err := program()
	if err != nil {
		return answer{}, err
	}
	timed, cancel := context.WithTimeout(ctx, photoTime)
	defer cancel()
	cmd := exec.CommandContext(timed, exe) // #nosec G204 -- this program itself
	cmd.Env = []string{childEnv + "=" + string(j) + " " + string(kind)}
	cmd.ExtraFiles = []*os.File{f}
	cmd.Stderr = os.Stderr
	// Never written to: its end tells the child that its parent is gone.
	if _, err := cmd.StdinPipe(); err != nil {
		return answer{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return answer{}, err
	}
	if err := cmd.Start(); err != nil {
		return answer{}, fmt.Errorf("imaging: the photo's process: %w", err)
	}
	var a answer
	a.images, err = ReadAnswer(out, &a)
	a.Err = ErrText(a.Err)
	if err == nil && a.err() == nil && j != jobSize {
		most := MaxPictureBytes
		if j == jobThumb {
			most = MaxThumbBytes
		}
		err = CheckPictures(a.images, most)
	}
	answered := err == nil || errors.Is(err, ErrAnswer)
	if answered {
		cancel() // it has nothing more to say
	}
	ended := cmd.Wait()
	switch {
	case err == nil:
		return a, a.err()
	case answered:
		return answer{}, fmt.Errorf("%w: %w", ErrBroken, err)
	case ctx.Err() != nil:
		return answer{}, ctx.Err()
	case timed.Err() != nil:
		return answer{}, ErrTooSlow
	case ended != nil:
		err = ended
	}
	return answer{}, fmt.Errorf("imaging: the photo's process: %w", err)
}

// run holds the heavy slot while a child does j on the photo at path.
func run(ctx context.Context, heavy Heavy, path string, kind Kind, j job) (answer, error) {
	if err := heavy.Acquire(ctx); err != nil {
		return answer{}, err
	}
	defer heavy.Release()
	f, err := os.Open(path) //nolint:gosec // caller-owned store path
	if err != nil {
		return answer{}, err
	}
	defer f.Close() //nolint:errcheck // read-only
	if heavy == nil {
		return ask(ctx, f, kind, j)
	}
	key := path
	switch {
	case j == jobRead:
	case j == jobThumb:
		key += thumbKey
	case strings.HasPrefix(string(j), jobFit):
		key += fitKey
	default:
		key += lookKey
	}
	if heavy.resting(key) {
		return answer{}, ErrTooSlow
	}
	if heavy.beforePhoto != nil {
		heavy.beforePhoto()
	}
	a, err := ask(ctx, f, kind, j)
	// Only the reading gives a photo up: looking at one must not switch it off.
	if errors.Is(err, ErrTooSlow) && heavy.rest(key) > 1 && j == jobRead {
		err = ErrGivenUp
	}
	// Ended by a signal that was not ours, most likely for memory: a picture
	// being looked at rests, or each view of a list would try it again.
	var exit *exec.ExitError
	if j != jobRead && errors.As(err, &exit) && !exit.Exited() {
		heavy.rest(key)
	}
	return a, err
}
