package mail

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	netmail "net/mail"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/charset" // importing it also decodes non-UTF-8 text parts
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/ses"
	"github.com/rossetv/archive/internal/settings"
)

// addressKeys are the headers a delivery address can appear in.
var addressKeys = []string{"To", "Cc", "Delivered-To", "X-Original-To"}

// entity is a message as it was read, with what its parsed header no longer shows.
type entity struct {
	*message.Entity
	lines *headerLines
}

func readEntity(raw []byte) (*entity, error) { return readFrom(bytes.NewReader(raw)) }

func readFrom(r io.Reader) (*entity, error) {
	lines := &headerLines{r: r}
	e, err := readMessage(lines)
	if err != nil {
		return nil, err
	}
	return &entity{e, lines}, nil
}

// readMessage reads a message, or one forwarded inside another, as far as its body.
func readMessage(r io.Reader) (*message.Entity, error) {
	e, err := message.ReadWithOptions(r, &message.ReadOptions{MaxHeaderBytes: limits.MaxMailHeaderBytes})
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		return nil, err
	}
	return e, nil
}

// headerLines passes a message through and notes how the lines of its header end,
// up to the first empty one.
type headerLines struct {
	r io.Reader
	// crlf, lf and cr: a line ends in CRLF, or in LF alone, or holds a CR of its own.
	crlf, lf, cr bool
	line         int // bytes in this line so far, its CR included
	last         byte
	body         bool // the header is over
}

func (l *headerLines) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	for i := 0; i < n && !l.body; i++ {
		b := p[i]
		afterCR := l.last == '\r'
		l.last = b
		if b != '\n' {
			l.cr = l.cr || afterCR
			l.line++
			continue
		}
		l.crlf, l.lf = l.crlf || afterCR, l.lf || !afterCR
		l.body = l.line == 0 || l.line == 1 && afterCR
		l.line = 0
	}
	return n, err
}

// readOneWay reports whether every mail program finds the same lines in the
// header, without which no sender check counts. A mailbox may hand over mail with
// LF throughout; what Amazon saves has CRLF.
func (e *entity) readOneWay(cfg settings.Mail) bool {
	return !e.lines.cr && (!e.lines.lf || !e.lines.crlf && !cfg.IsSES())
}

var addressParser = netmail.AddressParser{WordDecoder: &mime.WordDecoder{CharsetReader: charset.Reader}}

var (
	angled = regexp.MustCompile(`<([^<>]*@[^<>]*)>`)
	// oneAngled is a header that can only mean one mailbox: a name holding no
	// other address or quote, then the address.
	oneAngled = regexp.MustCompile(`^(?:[^<>@"()]|\([^<>@"()\\]*\))*<([^<>]*)>\s*$`)
)

// addresses returns the lower-cased addresses in the named header fields. A
// field that does not parse, such as one with an unquoted comma in a name,
// still gives what it holds in angle brackets.
func addresses(h message.Header, keys ...string) []string {
	var out []string
	for _, k := range keys {
		for f := h.FieldsByKey(k); f.Next(); {
			list, err := addressParser.ParseList(f.Value())
			if err != nil {
				for _, m := range angled.FindAllStringSubmatch(f.Value(), -1) {
					if a, err := addressParser.Parse(m[1]); err == nil {
						out = append(out, strings.ToLower(a.Address))
					}
				}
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
// headers, or "" when the message is not addressed to any of them. Mail through
// Amazon SES may also name it only in Amazon's block, as a blind copy does.
func deliveredTo(h message.Header, cfg settings.Mail) string {
	found := addresses(h, addressKeys...)
	if cfg.IsSES() {
		found = append(found, ses.SentFor(h))
	}
	for _, a := range found {
		for _, want := range cfg.AcceptAddresses {
			if strings.EqualFold(a, strings.TrimSpace(want)) {
				return a
			}
		}
	}
	return ""
}

// fromAddress is the one sender the From header names, or "" when it names none
// or several, is longer than an address can be, or cannot be read without
// guessing: the sender decides who may file.
func fromAddress(h message.Header) string {
	if h.FieldsByKey("From").Len() > 1 {
		return ""
	}
	// Names arrive in any bytes; the replacement is not one an address would hold.
	v := strings.ToValidUTF8(h.Get("From"), "\uFFFD")
	if list, err := addressParser.ParseList(v); err == nil {
		if len(list) != 1 { // an empty group parses, to nobody
			return ""
		}
		return knownAddress(list[0].Address)
	}
	if m := oneAngled.FindStringSubmatch(v); m != nil {
		if a, err := addressParser.Parse(m[1]); err == nil {
			return knownAddress(a.Address)
		}
	}
	return ""
}

func knownAddress(a string) string {
	if len(a) > limits.MailAddressBytes {
		return ""
	}
	return strings.ToLower(a)
}

// subjectOf is the subject, cut to limits.MailLineBytes.
func subjectOf(h message.Header) string {
	gh := gomail.Header{Header: h}
	s, err := gh.Subject()
	if err != nil {
		s = h.Get("Subject")
	}
	if len(s) > limits.MailLineBytes {
		s = strings.ToValidUTF8(s[:limits.MailLineBytes-len("…")], "") + "…"
	}
	return s
}

// messageID is the Message-ID. One longer than limits.MailLineBytes is known by
// its checksum, so that two that begin alike stay two.
func messageID(h message.Header) string {
	id := strings.Trim(strings.TrimSpace(h.Get("Message-Id")), "<>")
	if len(id) > limits.MailLineBytes {
		sum := sha256.Sum256([]byte(id))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return id
}

// stripComments removes parenthesised comments, which may nest, and closes up
// quoted strings so that each value is one word. whole is false when a comment
// or a quoted string is never closed.
func stripComments(s string) (out string, whole bool) {
	var b strings.Builder
	depth := 0
	quoted, escaped := false, false
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
		case r == '\\' && (quoted || depth > 0):
			escaped = true
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '(':
			depth++
			continue
		case r == ')' && depth > 0:
			depth--
			continue
		}
		if depth == 0 && (!quoted || r != ';' && !unicode.IsSpace(r)) {
			b.WriteRune(r)
		}
	}
	return b.String(), !quoted && depth == 0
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
		id, results, whole := authResults(fields.Value())
		if whole && !checksSender(results) {
			continue
		}
		return (trusted == "" || within(id, trusted)) && vouches(results, from[strings.LastIndex(from, "@")+1:])
	}
	return false
}

// spacedEquals finds the names read here when spaces surround their "=". Other
// values may end in "=", so no other one is closed up.
var spacedEquals = regexp.MustCompile(`(?i)(^|[\s;])(dmarc|dkim|spf|header\.(?:from|d|i))\s*=\s*`)

// authResults splits a header into its authserv-id and the words of each result.
func authResults(value string) (id string, results [][]string, whole bool) {
	text, whole := stripComments(value)
	segs := strings.Split(spacedEquals.ReplaceAllString(text, "$1$2="), ";")
	if f := strings.Fields(segs[0]); len(f) > 0 {
		id, _, _ = strings.Cut(f[0], "/")
	}
	for _, seg := range segs[1:] {
		if f := strings.Fields(seg); len(f) > 0 {
			results = append(results, f)
		}
	}
	return id, results, whole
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
			if !aboutAnotherFrom(r[1:], domain) {
				return true
			}
		case "dkim=pass":
			for _, f := range r[1:] {
				k, v, ok := strings.Cut(f, "=")
				if !ok {
					continue
				}
				switch strings.ToLower(k) {
				case "header.d":
					if aligned(v, domain) {
						return true
					}
				case "header.i": // an identity, local@domain: only the domain counts
					if at := strings.LastIndex(v, "@"); at >= 0 && aligned(v[at+1:], domain) {
						return true
					}
				}
			}
		}
	}
	return false
}

// aboutAnotherFrom reports whether a result says it was reached about a From
// domain other than this one.
func aboutAnotherFrom(props []string, domain string) bool {
	for _, p := range props {
		k, v, ok := strings.Cut(p, "=")
		if !ok || !strings.EqualFold(k, "header.from") {
			continue
		}
		v = strings.Trim(v, `"`)
		if normalDomain(v[strings.LastIndex(v, "@")+1:]) != normalDomain(domain) {
			return true
		}
	}
	return false
}

// normalDomain is a domain as written, in lower case and without its trailing dot.
func normalDomain(d string) string {
	return strings.TrimSuffix(strings.ToLower(d), ".")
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
	d, from = normalDomain(d), normalDomain(from)
	return d != "" && (d == from || strings.HasSuffix(from, "."+d) || strings.HasSuffix(d, "."+from))
}

// attachment is one part worth ingesting, with its position among the
// message's leaf parts so its ingest key is stable.
type attachment struct {
	Index int
	Name  string
}

// walked is what a pass over a message's parts found.
type walked struct {
	leaves int // leaf parts, which number the ingest keys
	files  int // parts handed to the caller
	// unopened names the parts that could not be opened.
	unopened []string
	broken   bool // the message ends early or is malformed: some of it may be missing
	// parts counts every part met, those that hold others too.
	parts int
	// partial: a limit kept some of the message from being read, or a message
	// forwarded inside it could not be opened.
	partial bool
}

var errMoreParts = errors.New("mail: more parts than are looked at")

// eachAttachment calls fn for every document-like part of the message: not
// text, and not a logo or signature (an inline image under the size
// threshold). A forwarded message is opened and its parts are walked too.
// Damage to the message, or more parts than are looked at, is reported in the
// result, never as an error.
func eachAttachment(e *entity, fn func(a attachment, r io.Reader) error) (walked, error) {
	var w walked
	err := w.walk(e.Entity, 0, 0, fn)
	if errors.Is(err, errMoreParts) {
		w.partial, err = true, nil
	}
	return w, err
}

// maxForwardDepth bounds how many forwarded messages are opened one inside
// another.
const maxForwardDepth = 4

// maxNesting bounds multiparts one inside another.
const maxNesting = 32

// partReader reads the parts of a multipart one after another. It ends at a
// header longer than limits.MaxPartHeaderBytes, which the library would read whole.
type partReader struct {
	mr   *textproto.MultipartReader
	src  *meter
	part *textproto.Part // the one read last
}

// partsOf gives the parts of e, or nil when it is no multipart.
func partsOf(e *message.Entity) *partReader {
	mt, params, _ := e.Header.ContentType()
	if !strings.HasPrefix(mt, "multipart/") {
		return nil
	}
	src := &meter{r: e.Body}
	return &partReader{mr: textproto.NewMultipartReader(src, params["boundary"]), src: src}
}

// next gives the next part, or io.EOF after the last. The body of the one before is gone then.
func (p *partReader) next() (*message.Entity, error) {
	if p.part != nil {
		// Read to its end here, so that what is metered is the next header alone.
		_ = p.part.Close()
	}
	p.src.on, p.src.left = true, limits.MaxPartHeaderBytes
	part, err := p.mr.NextPart()
	p.src.on = false
	if err != nil && !errors.Is(err, io.EOF) && p.src.left <= 0 {
		return nil, errLongHeader // which the library does not pass on as it is
	}
	if err != nil {
		return nil, err
	}
	p.part = part
	e, err := message.New(message.Header{Header: part.Header}, part)
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		return nil, err
	}
	return e, nil
}

var errLongHeader = errors.New("mail: the header of a part is too long")

// meter fails, while it is on, once left bytes are read.
type meter struct {
	r    io.Reader
	on   bool
	left int
}

func (m *meter) Read(p []byte) (int, error) {
	if !m.on {
		return m.r.Read(p)
	}
	if m.left <= 0 {
		return 0, errLongHeader
	}
	n, err := m.r.Read(p[:min(len(p), m.left)])
	m.left -= n
	return n, err
}

func (w *walked) walk(e *message.Entity, depth, nesting int, fn func(a attachment, r io.Reader) error) error {
	if w.parts++; w.parts > limits.MaxMailParts {
		return errMoreParts
	}
	if parts := partsOf(e); parts != nil {
		if nesting >= maxNesting {
			w.partial = true
			return nil
		}
		for {
			p, err := parts.next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if errors.Is(err, errLongHeader) {
				w.partial = true
				return nil
			}
			if err != nil {
				w.broken = true
				return nil
			}
			if err := w.walk(p, depth, nesting+1, fn); err != nil {
				return err
			}
		}
	}
	idx := w.leaves
	w.leaves++
	mt, params, err := e.Header.ContentType()
	if err != nil {
		mt = firstWord(mt)
	}
	disp, dparams, err := e.Header.ContentDisposition()
	if err != nil {
		disp = firstWord(disp)
	}
	body := io.Reader(&cutReader{r: e.Body, cut: &w.broken})
	name := dparams["filename"]
	if name == "" {
		name = params["name"]
	}
	name = shortName(name)
	shown := name
	if shown == "" {
		shown = unnamed(idx)
	}
	if mt == "message/rfc822" {
		// A forwarded message: its attachments count as this message's.
		var inner *message.Entity
		if depth < maxForwardDepth {
			inner, _ = readMessage(body)
		}
		if inner == nil {
			if w.full() {
				return errMoreParts
			}
			w.unopened, w.partial = append(w.unopened, shown), true
			return nil
		}
		return w.walk(inner, depth+1, nesting, fn)
	}
	if strings.HasPrefix(mt, "message/") || (strings.HasPrefix(mt, "text/") && disp != "attachment") {
		return nil
	}
	if strings.HasPrefix(mt, "image/") {
		head, err := io.ReadAll(io.LimitReader(body, limits.InlineImageSkipBytes))
		switch {
		case err != nil:
			body = errReader{err} // let fn meet the error and count the part
		case len(head) < limits.InlineImageSkipBytes && disp != "attachment" &&
			// A named image that says nothing of how it is shown is no part of a page.
			(name == "" || e.Header.Has("Content-Disposition") || e.Header.Has("Content-Id")):
			return nil
		}
		body = io.MultiReader(bytes.NewReader(head), body)
	}
	if w.full() {
		return errMoreParts
	}
	w.files++
	return fn(attachment{Index: idx, Name: name}, body)
}

// full reports that as many attachments were met as are read of one message.
func (w *walked) full() bool { return w.files+len(w.unopened) >= limits.MaxMailAttachments }

// shortName cuts a name longer than limits.MailNameBytes in its middle, so that
// its ending, such as ".pdf", stays.
func shortName(name string) string {
	const end = 32
	if len(name) <= limits.MailNameBytes {
		return name
	}
	start := limits.MailNameBytes - end - len("…")
	return strings.ToValidUTF8(name[:start], "") + "…" + strings.ToValidUTF8(name[len(name)-end:], "")
}

// unnamed is what a part without a name is called.
func unnamed(index int) string { return "attachment-" + strconv.Itoa(index+1) }

// firstWord is what a header that does not parse says first.
func firstWord(v string) string {
	v, _, _ = strings.Cut(strings.ToLower(v), ";")
	if f := strings.Fields(v); len(f) > 0 {
		return f[0]
	}
	return ""
}

// cutReader ends a part the message stops in the middle of, so that what did
// decode is kept, and notes that it was cut.
type cutReader struct {
	r   io.Reader
	cut *bool
}

func (c *cutReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		*c.cut = true
		err = io.EOF
	}
	return n, err
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// vouched is the sender check of the kind of inbox a message came through.
func vouched(cfg settings.Mail, e *entity, from string) bool {
	if !e.readOneWay(cfg) {
		return false
	}
	if cfg.IsSES() {
		return sesVouches(e.Header, from)
	}
	return authenticated(e.Header, trustedAuthserv(cfg), from)
}

// senderProven is the From address collection rules may act on: the header
// names one mailbox and the receiving server vouches for its domain. The sender
// check is off for providers that give no verdict, so one counts then only
// where it is known to be the provider's own.
func senderProven(cfg settings.Mail, e *entity) string {
	from := fromAddress(e.Header)
	if len(addresses(e.Header, "From")) != 1 || !vouched(cfg, e, from) || !cfg.RequireAuthenticated && !ownVerdict(cfg, e, from) {
		return ""
	}
	return from
}

// surelyProven reports whether a message that comes in through cfg's inbox is
// surely from its sender: the sender check is on, the sender passed it, and the
// verdict is known to be of the provider that runs the inbox.
func surelyProven(cfg settings.Mail, e *entity) bool {
	from := senderProven(cfg, e)
	return cfg.RequireAuthenticated && from != "" && ownVerdict(cfg, e, from)
}

// proof is what was known of a message's sender as it came in.
type proof struct {
	from string // what senderProven said
	sure bool   // what surelyProven said
}

// ownVerdict reports whether the verdict that vouched for from is known to be
// of the provider that runs the inbox.
func ownVerdict(cfg settings.Mail, e *entity, from string) bool {
	switch {
	case cfg.IsSES() || trustedAuthserv(cfg) != "":
		return true
	case within(cfg.Host, "imap.gmail.com"), within(cfg.Host, "imap.googlemail.com"):
		return authenticated(e.Header, "mx.google.com", from)
	}
	// Fastmail gives every message it receives a verdict, under names it does not publish.
	return within(cfg.Host, "imap.fastmail.com")
}
