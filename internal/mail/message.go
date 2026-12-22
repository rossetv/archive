package mail

import (
	"bytes"
	"errors"
	"io"
	netmail "net/mail"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode non-UTF-8 header and text parts
	gomail "github.com/emersion/go-message/mail"

	"github.com/rossetv/archive/internal/limits"
)

// addressKeys are the headers a delivery address can appear in.
var addressKeys = []string{"To", "Cc", "Delivered-To", "X-Original-To"}

func readEntity(raw []byte) (*message.Entity, error) {
	e, err := message.Read(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		return nil, err
	}
	return e, nil
}

// addresses returns the lower-cased addresses in the named header fields.
func addresses(h message.Header, keys ...string) []string {
	var out []string
	for _, k := range keys {
		for f := h.FieldsByKey(k); f.Next(); {
			list, err := netmail.ParseAddressList(f.Value())
			if err != nil {
				continue
			}
			for _, a := range list {
				out = append(out, strings.ToLower(a.Address))
			}
		}
	}
	return out
}

// deliveredTo returns the first accepted address found in the delivery
// headers, or "" when the message is not addressed to any of them.
func deliveredTo(h message.Header, accepted []string) string {
	for _, a := range addresses(h, addressKeys...) {
		for _, want := range accepted {
			if strings.EqualFold(a, strings.TrimSpace(want)) {
				return a
			}
		}
	}
	return ""
}

func fromAddress(h message.Header) string {
	a := addresses(h, "From")
	if len(a) == 0 {
		return ""
	}
	return a[0]
}

func subjectOf(h message.Header) string {
	gh := gomail.Header{Header: h}
	s, err := gh.Subject()
	if err != nil {
		return h.Get("Subject")
	}
	return s
}

func messageID(h message.Header) string {
	return strings.Trim(strings.TrimSpace(h.Get("Message-Id")), "<>")
}

// stripComments removes parenthesised comments, which may nest.
func stripComments(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// authenticated reports whether the topmost Authentication-Results header,
// the one the trusted server prepended, shows dmarc=pass or dkim=pass aligned
// with the From domain. Lower headers can be forged by the sender, so they
// are never read.
func authenticated(h message.Header, trusted, from string) bool {
	trusted = strings.TrimSpace(trusted)
	value := h.Get("Authentication-Results")
	if trusted == "" || value == "" {
		return false
	}
	segs := strings.Split(stripComments(value), ";")
	ids := strings.Fields(segs[0])
	if len(ids) == 0 {
		return false
	}
	id, _, _ := strings.Cut(ids[0], "/")
	if !strings.EqualFold(id, trusted) {
		return false
	}
	domain := from[strings.LastIndex(from, "@")+1:]
	for _, seg := range segs[1:] {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		method, result, _ := strings.Cut(fields[0], "=")
		if !strings.EqualFold(result, "pass") {
			continue
		}
		switch strings.ToLower(method) {
		case "dmarc":
			return true
		case "dkim":
			for _, f := range fields[1:] {
				if k, v, ok := strings.Cut(f, "="); ok && strings.EqualFold(k, "header.d") && aligned(v, domain) {
					return true
				}
			}
		}
	}
	return false
}

// aligned is relaxed DKIM alignment: the signing domain and the From domain
// are the same or one is a subdomain of the other.
func aligned(d, from string) bool {
	d, from = strings.ToLower(d), strings.ToLower(from)
	return d != "" && (d == from || strings.HasSuffix(from, "."+d) || strings.HasSuffix(d, "."+from))
}

// attachment is one part worth ingesting, with its position among the
// message's leaf parts so its ingest key is stable.
type attachment struct {
	Index int
	Name  string
}

// eachAttachment calls fn for every document-like part of the message:
// not text, and not a logo or signature (an image under the size threshold).
// A forwarded message is opened and its parts are walked too.
func eachAttachment(e *message.Entity, fn func(a attachment, r io.Reader) error) error {
	n := 0
	return walk(e, &n, 0, fn)
}

// maxForwardDepth bounds how many forwarded messages are opened one inside
// another.
const maxForwardDepth = 4

func walk(e *message.Entity, n *int, depth int, fn func(a attachment, r io.Reader) error) error {
	if mr := e.MultipartReader(); mr != nil {
		for {
			p, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
				return err
			}
			if err := walk(p, n, depth, fn); err != nil {
				return err
			}
		}
	}
	idx := *n
	*n++
	mt, params, _ := e.Header.ContentType()
	disp, dparams, _ := e.Header.ContentDisposition()
	if mt == "message/rfc822" {
		// A forwarded message: its attachments count as this message's.
		if depth >= maxForwardDepth {
			return nil
		}
		inner, err := message.Read(e.Body)
		if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
			return nil // an unreadable forward is skipped; the rest is still filed
		}
		return walk(inner, n, depth+1, fn)
	}
	if strings.HasPrefix(mt, "message/") || (strings.HasPrefix(mt, "text/") && disp != "attachment") {
		return nil
	}
	name := dparams["filename"]
	if name == "" {
		name = params["name"]
	}
	a := attachment{Index: idx, Name: name}
	body := e.Body
	if strings.HasPrefix(mt, "image/") {
		head, err := io.ReadAll(io.LimitReader(body, limits.InlineImageSkipBytes))
		if err != nil {
			return nil // undecodable image: skip the part
		}
		if len(head) < limits.InlineImageSkipBytes {
			return nil
		}
		body = io.MultiReader(bytes.NewReader(head), body)
	}
	return fn(a, body)
}
