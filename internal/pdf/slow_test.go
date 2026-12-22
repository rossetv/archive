package pdf

import (
	"errors"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
)

func TestAPhotoGivenUpOnIsNotDecodedAgainUntilForgotten(t *testing.T) {
	t.Parallel()
	store, sha := files.New(t.TempDir()), strings.Repeat("ab", 32)
	ran := 0
	try := func(result error) error {
		return Photo(store, sha, SlowMark, func() error { ran++; return result })
	}
	if err := try(imaging.ErrTooSlow); !errors.Is(err, imaging.ErrTooSlow) || try(nil) != nil || ran != 2 {
		t.Fatalf("slow once: %v, ran %d", err, ran)
	}
	_ = try(imaging.ErrGivenUp)
	if err := try(nil); !errors.Is(err, imaging.ErrTooSlow) || ran != 3 {
		t.Fatalf("given up: %v, ran %d", err, ran)
	}
	if err := ForgetSlow(store, imaging.NewHeavy(), sha); err != nil {
		t.Fatal(err)
	}
	if err := try(nil); err != nil || ran != 4 {
		t.Errorf("forgotten: %v, ran %d", err, ran)
	}
}
