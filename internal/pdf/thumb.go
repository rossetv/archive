package pdf

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math"
	"os"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

// ThumbVariant names the thumbnail among a blob's derived files.
const ThumbVariant = "thumb"

// Opener is what SaveThumbnail needs of the engine.
type Opener interface {
	Open(ctx context.Context, path string) (*Doc, error)
}

// SaveThumbnail keeps a picture of the top of the first page of the blob sha, a
// PDF or a photo. A file that can never give one, one whose first page will not
// draw on a new engine either among them, gets an empty picture, so it is not
// tried again. It is best effort: a failure is only logged.
func SaveThumbnail(ctx context.Context, engine Opener, heavy imaging.Heavy, store *files.Store, sha, mime string) {
	if f, err := store.OpenDerived(sha, ThumbVariant); err == nil {
		_ = f.Close()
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
			if errors.Is(err, ErrFailed) {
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
	if err != nil && ctx.Err() == nil {
		slog.Warn("pdf: thumbnail", "sha", sha, "err", err)
	}
}

func pageThumbnail(ctx context.Context, engine Opener, path string) (data []byte, err error) {
	doc, err := engine.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = doc.Close(context.WithoutCancel(ctx)) }()
	size := func(pw, ph float64) (int, int) {
		if pw <= 0 || ph <= 0 {
			return 0, 0
		}
		// The area bound keeps a page a few points wide and metres long small.
		s := min(limits.ThumbWidth/pw, math.Sqrt(limits.PageLargePixels/(pw*ph)))
		return max(1, int(pw*s+0.5)), max(1, int(ph*s+0.5))
	}
	err = doc.render(ctx, 1, size, func(img image.Image) error {
		if sub, ok := img.(interface {
			SubImage(image.Rectangle) image.Image
		}); ok {
			b := img.Bounds()
			img = sub.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+min(b.Dy(), imaging.ThumbHeight(b.Dx()))))
		}
		data, err = imaging.EncodeThumb(img)
		return err
	})
	// The engine is sound, so a page it will not draw never will be.
	if err != nil && ctx.Err() == nil && !errors.Is(err, ErrClosed) && !errors.Is(err, ErrFailed) {
		err = fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return data, err
}
