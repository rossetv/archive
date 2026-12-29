package pdf

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

// ThumbVariant and SmallThumbVariant name the two thumbnails among a blob's
// derived files: a tile's and a list row's. A name changes when a page comes to
// be drawn differently, so that no picture drawn before is used again.
const (
	ThumbVariant      = "thumbnotes"
	SmallThumbVariant = "thumbnotes240"
	SmallThumbWidth   = limits.ThumbWidth / 2
)

// Opener is what SaveThumbnail needs of the engine.
type Opener interface {
	Open(ctx context.Context, path string) (*Doc, error)
}

// SaveThumbnail keeps both pictures of the top of the first page of the blob
// sha, a PDF or a photo. A file that can never give one, one whose first page will not
// draw on a new engine either among them, gets an empty picture, so it is not
// tried again. It is best effort: a failure is only logged.
func SaveThumbnail(ctx context.Context, engine Opener, heavy imaging.Heavy, store *files.Store, sha, mime string) {
	if f, err := store.OpenDerived(sha, ThumbVariant); err == nil {
		_ = f.Close()
		return
	}
	// Not tried for a photo already given up on: opening it must not spend the
	// time limit again.
	if GivenUp(store, sha) {
		return
	}
	path, err := store.Path(sha)
	if err == nil {
		_, err = os.Stat(path)
	}
	var data []byte
	if err == nil {
		if kind, ok := imaging.KindOfMIME(mime); ok {
			data, err = imaging.Thumbnail(ctx, heavy, path, kind)
		} else if mime == "application/pdf" {
			data, err = pageThumbnail(ctx, engine, path)
			// The failure dropped the engine, so this second try is on a new one.
			if errors.Is(err, ErrFailed) {
				data, err = pageThumbnail(ctx, engine, path)
			}
			// A page may be slow only because the machine is busy.
			if errors.Is(err, ErrFailed) && !errors.Is(err, ErrTooSlow) {
				slog.Warn("pdf: thumbnail", "sha", sha, "err", err)
				data, err = nil, nil
			}
		}
	}
	for _, permanent := range []error{ErrEncrypted, ErrTooManyPages, ErrInvalid, imaging.ErrTooLarge, imaging.ErrBroken} {
		if errors.Is(err, permanent) {
			data, err = nil, nil
		}
	}
	if err == nil {
		err = store.PutDerived(sha, ThumbVariant, data)
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("pdf: thumbnail", "sha", sha, "err", err)
		}
		return
	}
	SaveSmallThumbnail(ctx, store, sha)
}

// SaveSmallThumbnail keeps the small picture of the blob sha, made from the
// larger one, or an empty one beside an empty one or one that is too large for a
// thumbnail. Without the larger it does nothing. It is best effort, like
// SaveThumbnail.
func SaveSmallThumbnail(ctx context.Context, store *files.Store, sha string) {
	if f, err := store.OpenDerived(sha, SmallThumbVariant); err == nil {
		_ = f.Close()
		return
	}
	f, err := store.OpenDerived(sha, ThumbVariant)
	if err != nil {
		return
	}
	data, err := io.ReadAll(f)
	_ = f.Close()
	if err == nil && len(data) > 0 {
		data, err = imaging.Shrink(ctx, data, SmallThumbWidth)
		if errors.Is(err, imaging.ErrTooLarge) {
			slog.Warn("pdf: small thumbnail", "sha", sha, "err", err)
			data, err = nil, nil
		}
	}
	if err == nil {
		err = store.PutDerived(sha, SmallThumbVariant, data)
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("pdf: small thumbnail", "sha", sha, "err", err)
	}
}

func pageThumbnail(ctx context.Context, engine Opener, path string) ([]byte, error) {
	doc, err := engine.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = doc.Close(context.WithoutCancel(ctx)) }()
	a, err := doc.use(ctx, request{Op: opThumb, Page: 1})
	return a.image(), err
}
