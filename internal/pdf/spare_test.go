package pdf

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rossetv/archive/internal/imaging"
)

// started is a process of a counted engine.
type started struct {
	*child
	files []string // each file it was handed, in order, once per run of calls
	ended bool
}

// counted runs f, under a fake clock, on an engine whose processes take start
// to load and 2 ms to answer.
func counted(t *testing.T, heavy imaging.Heavy, start time.Duration, f func(t *testing.T, e *Engine, all func() []started, files []string)) {
	t.Helper()
	var files []string
	for range 3 {
		files = append(files, write(t, textPDF("hello")))
	}
	synctest.Test(t, func(t *testing.T) {
		e := New(WithHeavy(heavy))
		defer func() { _ = e.Close() }()
		var mu sync.Mutex
		var list []*started
		e.start = func(string) (*child, error) {
			time.Sleep(start)
			s := &started{}
			s.child = fakeChild(func(q request) (answer, bool) {
				time.Sleep(2 * time.Millisecond)
				mu.Lock()
				defer mu.Unlock()
				if len(s.files) == 0 || s.files[len(s.files)-1] != q.Path {
					s.files = append(s.files, q.Path)
				}
				return answer{Pages: 200, images: [][]byte{{1}}}, true
			})
			end := s.end
			s.end = func() {
				mu.Lock()
				s.ended = true
				mu.Unlock()
				end()
			}
			mu.Lock()
			defer mu.Unlock()
			list = append(list, s)
			return s.child, nil
		}
		f(t, e, func() []started {
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			var now []started
			for _, s := range list {
				now = append(now, *s)
			}
			return now
		}, files)
	})
}

func read(ctx context.Context, e *Engine, path string, pages int) error {
	d, err := e.Open(ctx, path)
	for n := 1; err == nil && n <= pages; n++ {
		_, err = d.PageText(ctx, n)
	}
	if err == nil {
		err = d.Close(ctx)
	}
	return err
}

func alive(all []started) (n int) {
	for _, s := range all {
		if !s.ended {
			n++
		}
	}
	return n
}

func TestTheQuickCallsOfOneFileAreServedTogether(t *testing.T) {
	counted(t, nil, 50*time.Millisecond, func(t *testing.T, e *Engine, all func() []started, files []string) {
		var g sync.WaitGroup
		for _, path := range files {
			g.Go(func() {
				if err := read(t.Context(), e, path, 5); err != nil {
					t.Error(err)
				}
			})
		}
		g.Wait()
		used := 0
		for _, s := range all() {
			used += len(s.files)
		}
		if used != len(files) {
			t.Errorf("%d processes used for %d files", used, len(files))
		}
	})
}

func TestALongReadingLetsAnotherFileIn(t *testing.T) {
	counted(t, nil, 0, func(t *testing.T, e *Engine, _ func() []started, files []string) {
		var g sync.WaitGroup
		g.Go(func() {
			if err := read(t.Context(), e, files[0], 200); err != nil {
				t.Error(err)
			}
		})
		time.Sleep(10 * time.Millisecond)
		began := time.Now()
		if err := read(t.Context(), e, files[1], 1); err != nil {
			t.Error(err)
		}
		if took := time.Since(began); took > 100*time.Millisecond {
			t.Errorf("the other file waited %v", took)
		}
		g.Wait()
	})
}

func TestTheNextFileFindsAProcessReady(t *testing.T) {
	counted(t, nil, 50*time.Millisecond, func(t *testing.T, e *Engine, _ func() []started, files []string) {
		if err := read(t.Context(), e, files[0], 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		began := time.Now()
		if err := read(t.Context(), e, files[1], 1); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(began); took >= 50*time.Millisecond {
			t.Errorf("the next file took %v, as long as a start", took)
		}
	})
}

func TestNoProcessIsLeftWaitingWhenIdleOrBesideAPhoto(t *testing.T) {
	heavy := imaging.NewHeavy()
	photo := write(t, []byte("\xff\xd8\xff not a photo"))
	for name, end := range map[string]func(){
		"idle":    func() { time.Sleep(2 * time.Minute) },
		"a photo": func() { _, _ = imaging.Thumbnail(context.Background(), heavy, photo, imaging.JPEG) },
	} {
		t.Run(name, func(t *testing.T) {
			counted(t, heavy, 50*time.Millisecond, func(t *testing.T, e *Engine, all func() []started, files []string) {
				if err := read(t.Context(), e, files[0], 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Second)
				if n := alive(all()); n != 2 {
					t.Fatalf("%d processes, want the file's and one waiting", n)
				}
				end()
				if n := alive(all()); n != 0 {
					t.Errorf("%d processes left", n)
				}
			})
		})
	}
}

func TestAProcessThatEndedWhileWaitingIsReplaced(t *testing.T) {
	counted(t, nil, 0, func(t *testing.T, e *Engine, all func() []started, files []string) {
		if err := read(t.Context(), e, files[0], 1); err != nil {
			t.Fatal(err)
		}
		for _, s := range all() {
			s.end()
		}
		if err := read(t.Context(), e, files[1], 1); err != nil {
			t.Error(err)
		}
	})
}

func TestProcessesThatAlwaysEndAreNotStartedWithoutEnd(t *testing.T) {
	counted(t, nil, 0, func(t *testing.T, e *Engine, _ func() []started, files []string) {
		starts := 0
		var mu sync.Mutex
		e.start = func(string) (*child, error) {
			mu.Lock()
			defer mu.Unlock()
			starts++
			c := fakeChild(func(request) (answer, bool) { return answer{}, false })
			c.end()
			return c, nil
		}
		for _, path := range files {
			if _, err := e.Open(t.Context(), path); !errors.Is(err, ErrFailed) {
				t.Errorf("%v, want ErrFailed", err)
			}
		}
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if starts > 3*len(files) {
			t.Errorf("%d processes started for %d files", starts, len(files))
		}
	})
}

func TestAMachineSlowToStartAProcessKeepsNoneWaiting(t *testing.T) {
	counted(t, nil, 5*time.Second, func(t *testing.T, e *Engine, all func() []started, files []string) {
		if err := read(t.Context(), e, files[0], 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		if n := len(all()); n != 1 {
			t.Errorf("%d processes started, want the file's only", n)
		}
	})
}
