package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"strings"

	"github.com/rossetv/archive/internal/health"
)

var trySchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["ok"],"properties":{"ok":{"type":"boolean"}}}`)

// Try makes the smallest real call of a step ("read", "classify" or "embed"),
// to see whether the model can do it. What is sent is known to be sound, so a
// refusal of it is the model's.
func (c *Client) Try(ctx context.Context, step, model string) (err error) {
	defer func() {
		var e *Error
		if errors.As(err, &e) && e.Kind == Permanent && e.Summary != "" && e.Fault == "" {
			why := strings.TrimPrefix(e.Message, e.Summary)
			err = &Error{Kind: Permanent, Fault: health.FaultModel, Summary: c.modelRefused(), Message: c.modelRefused() + why}
		}
	}()
	switch step {
	case "read":
		var page bytes.Buffer
		if err := jpeg.Encode(&page, image.NewGray(image.Rect(0, 0, 32, 32)), nil); err != nil {
			return err
		}
		_, _, err = c.OCR(ctx, model, [][]byte{page.Bytes()})
	case "classify":
		_, _, err = c.Classify(ctx, model, "This is a connection test. Answer with ok set to true.", "", "Water bill\nAmount due: 10.00", trySchema)
	case "embed":
		_, _, err = c.Embed(ctx, model, []string{"test"})
	}
	return err
}
