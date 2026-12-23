package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/rossetv/archive/internal/limits"
)

func TestPutRefusesAFileTheDiskHasNoRoomFor(t *testing.T) {
	const max = 1000
	for name, c := range map[string]struct {
		free uint64
		err  error
		want error
	}{
		"one byte short":          {free: limits.MinFreeDiskBytes + max - 1, want: ErrNoSpace},
		"just enough":             {free: limits.MinFreeDiskBytes + max},
		"free space not readable": {err: errors.New("no statfs")},
	} {
		s := New(t.TempDir())
		s.FreeSpace = func(string) (uint64, error) { return c.free, c.err }
		r := strings.NewReader("hello")
		_, _, err := s.Put(context.Background(), r, max)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
		if c.want != nil && r.Len() != 5 {
			t.Errorf("%s: the file was read", name)
		}
	}
}

func TestPutThatRunsOutOfDiskLeavesNothing(t *testing.T) {
	for _, full := range []error{syscall.ENOSPC, syscall.EDQUOT} {
		s := New(t.TempDir())
		_, _, err := s.Put(context.Background(), io.MultiReader(strings.NewReader("part"), iotest.ErrReader(full)), 1000)
		if !errors.Is(err, ErrNoSpace) {
			t.Fatalf("%v: err = %v", full, err)
		}
		left, err := os.ReadDir(filepath.Join(s.root, "files"))
		if err != nil || len(left) != 0 {
			t.Fatalf("%v: left %v, %v", full, left, err)
		}
	}
}

func TestFreeSpaceOfAFolderIsRead(t *testing.T) {
	if free, err := diskFree(t.TempDir()); err != nil || free == 0 {
		t.Fatalf("free = %d, err = %v", free, err)
	}
}
