package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
)

var trySchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["ok"],"properties":{"ok":{"type":"boolean"}}}`)

// Try makes the smallest real call of a step ("read", "classify" or "embed"),
// to see whether the model can do it.
func (c *Client) Try(ctx context.Context, step, model string) error {
	var err error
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
