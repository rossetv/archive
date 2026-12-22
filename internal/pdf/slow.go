package pdf

import (
	"errors"
	"log/slog"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
)

// SlowMark is the mark of a photo whose reading was given up on: an empty
// derived file.
const SlowMark = "slow"

// GivenUp reports whether the photo sha carries SlowMark.
func GivenUp(store *files.Store, sha string) bool {
	f, err := store.OpenDerived(sha, SlowMark)
	if err == nil {
		_ = f.Close()
	}
	return err == nil
}

// Photo runs the reading of the photo sha, unless it was given up on, and marks
// it when read gives up. A marked photo is imaging.ErrTooSlow.
func Photo(store *files.Store, sha string, read func() error) error {
	if GivenUp(store, sha) {
		return imaging.ErrTooSlow
	}
	err := read()
	if errors.Is(err, imaging.ErrGivenUp) {
		if perr := store.PutDerived(sha, SlowMark, nil); perr != nil {
			slog.Warn("pdf: could not mark a slow photo", "sha", sha, "err", perr)
		}
	}
	return err
}

// ForgetSlow lets the photo sha be tried afresh.
func ForgetSlow(store *files.Store, heavy imaging.Heavy, sha string) error {
	path, err := store.Path(sha)
	if err != nil {
		return err
	}
	heavy.Forget(path)
	return store.RemoveDerived(sha, SlowMark)
}
