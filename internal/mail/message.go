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

	"github.com/rossetv/archive/internal/settings"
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

// authenticated reports whether the receiving server vouches for the From
// domain, with dmarc=pass or an aligned dkim=pass. The server writes its
// results above whatever the sender wrote, so the topmost header holding a
// sender check decides alone and any below it are never read. Headers above it
// that check something else are passed over: iCloud, for one, writes a header
// per check, with BIMI and ARC on top.
//
// trusted is the authserv-id that header must carry, or a parent domain of it.
// When empty, any id is believed.
func authenticated(h message.Header, trusted, from string) bool {
	fields := h.FieldsByKey("Authentication-Results")
	for fields.Next() {
		id, results := authResults(fields.Value())
		if !checksSender(results) {
			continue
		}
		return (trusted == "" || within(id, trusted)) && vouches(results, from[strings.LastIndex(from, "@")+1:])
	}
	return false
}

// authResults splits a header into its authserv-id and the words of each result.
func authResults(value string) (id string, results [][]string) {
	segs := strings.Split(stripComments(value), ";")
	if f := strings.Fields(segs[0]); len(f) > 0 {
		id, _, _ = strings.Cut(f[0], "/")
	}
	for _, seg := range segs[1:] {
		if f := strings.Fields(seg); len(f) > 0 {
			results = append(results, f)
		}
	}
	return id, results
}

func checksSender(results [][]string) bool {
	for _, r := range results {
		switch method, _, _ := strings.Cut(strings.ToLower(r[0]), "="); method {
		case "dmarc", "dkim", "spf":
			return true
		}
	}
	return false
}

func vouches(results [][]string, domain string) bool {
	for _, r := range results {
		switch strings.ToLower(r[0]) {
		case "dmarc=pass":
			return true
		case "dkim=pass":
			for _, f := range r[1:] {
				if k, v, ok := strings.Cut(f, "="); ok && strings.EqualFold(k, "header.d") && aligned(v, domain) {
					return true
				}
			}
		}
	}
	return false
}

// trustedAuthserv is the authserv-id to insist on. iCloud's is known, so it
// need not be set there.
func trustedAuthserv(cfg settings.Mail) string {
	if t := strings.TrimSpace(cfg.TrustedAuthservID); t != "" {
		return t
	}
	if within(cfg.Host, "mail.me.com") {
		return "icloud.com"
	}
	return ""
}

// within reports whether host is domain or a name under it.
func within(host, domain string) bool {
	host, domain = strings.ToLower(host), strings.ToLower(domain)
	return host == domain || strings.HasSuffix(host, "."+domain)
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
