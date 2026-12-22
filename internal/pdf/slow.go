package pdf

import (
	"errors"
	"log/slog"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
)

// The marks of a photo given up on, among a blob's derived files: an empty
// file each.
const (
	SlowMark      = "slow"      // reading and showing it
	slowThumbMark = "slowthumb" // making its thumbnail
)

// Photo runs decode on the photo sha, unless it carries mark, and gives it that
// mark when decode gives up. A marked photo is imaging.ErrTooSlow.
func Photo(store *files.Store, sha, mark string, decode func() error) error {
	if marked(store, sha, mark) {
		return imaging.ErrTooSlow
	}
	err := decode()
	if errors.Is(err, imaging.ErrGivenUp) {
		if perr := store.PutDerived(sha, mark, nil); perr != nil {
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
	return errors.Join(store.RemoveDerived(sha, SlowMark), store.RemoveDerived(sha, slowThumbMark))
}

func marked(store *files.Store, sha, mark string) bool {
	f, err := store.OpenDerived(sha, mark)
	if err == nil {
		_ = f.Close()
	}
	return err == nil
}
