package mail

import (
	"context"
	"database/sql"
	"errors"
	"html"
	"io"
	"regexp"
	"strings"
	"unicode"

	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/limits"
)

const (
	// maxHeldText is how many characters of a held message's words are shown.
	maxHeldText = 20_000
	// maxTextSource is how much of each kind of text part is read to find them.
	maxTextSource = 2 << 20
	// A tag may be as long as the part: only this much of its attributes is looked at.
	maxAttributes = 8 << 10
	// maxOpen is how many elements one inside another are followed.
	maxOpen = 256
)

// HeldText returns the words of a held message as plain text: its text parts
// and those of a message forwarded with it, HTML without its markup, and the
// plain one where a message gives both. They are a stranger's: show
// them only as text. cut is set when not all of them are returned.
func (s *Service) HeldText(ctx context.Context, id int64) (text string, cut bool, err error) {
	var sha string
	err = s.DB.R.QueryRowContext(ctx, `SELECT blob_sha256 FROM held_mail WHERE id = ? AND dropped_at IS NULL`, id).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	e, read, done, err := s.openHeld(sha)
	if err != nil {
		return "", false, err
	}
	defer done()
	words := &wordReader{plainRoom: maxTextSource, markupRoom: maxTextSource, parts: limits.MaxMailParts}
	text, _, cut = words.of(e.Entity, 0, 0)
	if read.err != nil {
		return "", false, read.err
	}
	return text, cut, nil
}

// wordReader gathers a message's words, reading no more than its room and so many parts.
type wordReader struct{ plainRoom, markupRoom, parts int }

// of returns the words of e, and whether all of them came from plain text.
func (w *wordReader) of(e *message.Entity, nesting, forwarded int) (text string, plain, cut bool) {
	if w.parts--; w.parts < 0 {
		return "", true, true
	}
	mediaType, _, err := e.Header.ContentType()
	if err != nil {
		mediaType = firstWord(mediaType)
	}
	disp, _, err := e.Header.ContentDisposition()
	if err != nil {
		disp = firstWord(disp)
	}
	if parts := partsOf(e); parts != nil {
		if nesting >= maxNesting {
			return "", true, true
		}
		var all []string
		var chosen string
		var chosenPlain, chosenCut bool
		plain = true
		for w.parts >= 0 {
			p, err := parts.next()
			if err != nil {
				break // the end, or a message that breaks off
			}
			t, isPlain, isCut := w.of(p, nesting+1, forwarded)
			cut = cut || isCut
			if t == "" {
				continue
			}
			all = append(all, t)
			plain = plain && isPlain
			if chosen == "" || isPlain && !chosenPlain {
				chosen, chosenPlain, chosenCut = t, isPlain, isCut
			}
		}
		// The alternatives say the same thing, so one of them is enough.
		if mediaType == "multipart/alternative" && chosen != "" {
			return chosen, chosenPlain, chosenCut
		}
		text, long := tidy(strings.Join(all, "\n\n"))
		return text, plain, cut || long
	}
	switch {
	case mediaType == "message/rfc822":
		if forwarded >= maxForwardDepth {
			return "", true, true
		}
		inner, err := readMessage(e.Body)
		if err != nil {
			return "", true, false
		}
		return w.of(inner, nesting, forwarded+1)
	case disp == "attachment":
		return "", true, false
	case mediaType == "text/html":
		src, partCut := readPart(e.Body, &w.markupRoom)
		text, long := tidy(htmlText(src))
		return text, false, partCut || long
	// A message that names no type is plain text.
	case mediaType == "text/plain" || mediaType == "" && disp == "":
		src, partCut := readPart(e.Body, &w.plainRoom)
		text, long := tidy(src)
		return text, true, partCut || long
	}
	return "", true, false
}

// readPart reads a part as far as room allows, and as far as it goes if it
// breaks off. cut is set when there was more.
func readPart(r io.Reader, room *int) (s string, cut bool) {
	var b strings.Builder
	n, _ := io.Copy(&b, io.LimitReader(r, int64(*room)))
	*room -= int(n)
	more, _ := r.Read(make([]byte, 1))
	return b.String(), more > 0
}

var (
	trailingSpace = regexp.MustCompile(`[ \t\x{a0}\x{200c}\x{200d}]+\n`)
	blankLines    = regexp.MustCompile(`\n{3,}`)
	lineEnds      = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n")
)

// tidy drops what does not show or could reorder what does, and caps the length.
func tidy(s string) (text string, cut bool) {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		// The two joiners are part of how some scripts and emoji are written.
		case r == '\u200c' || r == '\u200d':
			return r
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u034f':
			return -1
		}
		return r
	}, lineEnds.Replace(strings.ToValidUTF8(s, "\uFFFD")))
	s = blankLines.ReplaceAllString(trailingSpace.ReplaceAllString(s, "\n"), "\n\n")
	s = strings.TrimSpace(s)
	n := 0
	for i := range s {
		if n == maxHeldText {
			return strings.TrimSpace(s[:i]), true
		}
		n++
	}
	return s, false
}

var (
	// A value cut off before its closing quote is still all value.
	tagAttribute = regexp.MustCompile(`([^\s=/"'>]+)(?:\s*=\s*("[^"]*"?|'[^']*'?|[^\s"'>]+))?`)
)

// Elements whose content is not text to read, and may hold "<".
var rawElements = map[string]bool{"script": true, "style": true, "title": true, "iframe": true, "noembed": true, "noframes": true}

var voidElements = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}

// Elements that start on a line of their own; those marked true are set apart by a blank one.
var blockElements = map[string]bool{"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"blockquote": true, "address": false, "article": false, "aside": false, "body": false, "caption": false, "center": false,
	"dd": false, "div": false, "dl": false, "dt": false, "figure": false, "footer": false, "header": false, "hr": false,
	"li": false, "nav": false, "ol": false, "pre": false, "section": false, "table": false, "tr": false, "ul": false}

// htmlText is what an HTML document says, without tags, scripts, styles or what
// its own markup hides. It is not a sanitiser: the result is text, never HTML.
// Where the markup leaves it unsure whether something shows, it is shown.
func htmlText(src string) string {
	var shown, aside strings.Builder
	b := &shown
	var open []string
	hidden := -1 // where in open the element being left out is
	pre := 0
	// popTo closes open[i] and all inside it.
	popTo := func(i int) {
		open = open[:i]
		if hidden >= i {
			hidden, b = -1, &shown
		}
	}
	say := func(s string) {
		s = html.UnescapeString(s)
		if pre > 0 {
			b.WriteString(s)
			return
		}
		for _, r := range s {
			if strings.ContainsRune(" \t\r\n\f", r) {
				if out := b.String(); out != "" && !strings.HasSuffix(out, " ") && !strings.HasSuffix(out, "\n") {
					b.WriteByte(' ')
				}
				continue
			}
			b.WriteRune(r)
		}
	}
	for src != "" {
		i := strings.IndexByte(src, '<')
		if i < 0 {
			say(src)
			break
		}
		say(src[:i])
		src = src[i:]
		if rest, ok := strings.CutPrefix(src, "<!--"); ok {
			// "<!-->" and "<!--->" are whole comments.
			if after, ok := strings.CutPrefix(strings.TrimPrefix(rest, "-"), ">"); ok {
				src = after
			} else {
				_, src, _ = strings.Cut(rest, "-->")
			}
			continue
		}
		start, closing := 1, strings.HasPrefix(src, "</")
		if closing {
			start = 2
		}
		if start >= len(src) || !isLetter(src[start]) {
			if len(src) > 1 && strings.IndexByte("!?/", src[1]) >= 0 {
				_, src, _ = strings.Cut(src, ">")
			} else {
				say("<")
				src = src[1:]
			}
			continue
		}
		nameEnd, end := start, tagEnd(src, start)
		if end < 0 {
			break
		}
		for nameEnd < end-1 && strings.IndexByte(" \t\r\n\f/", src[nameEnd]) < 0 {
			nameEnd++
		}
		name, attrs := strings.ToLower(src[start:nameEnd]), src[nameEnd:end-1]
		src = src[end:]
		// A slash does not close one of these, whatever it says.
		if !closing && rawElements[name] {
			src = src[closer(src, name):]
			continue
		}
		switch {
		case closing:
			// What follows </body> still shows, so it closes nothing.
			for i := len(open) - 1; i >= 0 && name != "body" && name != "html"; i-- {
				if open[i] == name {
					popTo(i)
					break
				}
			}
		case !voidElements[name] && !strings.HasSuffix(attrs, "/"):
			for i := closedBy(open, name); i >= 0; i = closedBy(open, name) {
				popTo(i)
			}
			if len(open) < maxOpen {
				open = append(open, name)
				if hidden < 0 && hides(name, attrs[:min(len(attrs), maxAttributes)]) {
					hidden, b = len(open)-1, &aside
					aside.Reset()
				}
			}
		}
		if name == "pre" {
			if closing {
				pre = max(pre-1, 0)
			} else {
				pre++
			}
		}
		apart, block := blockElements[name]
		switch {
		case name == "br":
			b.WriteByte('\n')
		case name == "td" || name == "th":
			say(" ")
		case block && b.Len() > 0:
			want := "\n"
			if apart {
				want = "\n\n"
			}
			for !strings.HasSuffix(b.String(), want) {
				b.WriteByte('\n')
			}
		}
	}
	// Hidden and never closed: more likely a slip in the markup than a whole email meant to be unseen.
	if hidden >= 0 {
		shown.WriteByte('\n')
		shown.WriteString(aside.String())
	}
	return shown.String()
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// tagEnd is the index after the ">" that ends the tag src starts with, or -1.
// Quotes count only as an attribute's value, as in "a > b".
func tagEnd(src string, from int) int {
	var quote, last byte
	for i := from; i < len(src); i++ {
		switch c := src[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && last == '=':
			quote, last = c, c
		case c == '>':
			return i + 1
		case strings.IndexByte(" \t\r\n\f", c) < 0:
			last = c
		}
	}
	return -1
}

// closer is where the end tag of a raw element starts in src, or its length.
func closer(src, name string) int {
	for at := 0; ; at += 2 {
		i := strings.Index(src[at:], "</")
		if i < 0 {
			return len(src)
		}
		at += i
		if after := src[at+2:]; len(after) >= len(name) && strings.EqualFold(after[:len(name)], name) {
			return at
		}
	}
}

func hides(name, attrs string) bool {
	if name == "template" {
		return true
	}
	for _, a := range tagAttribute.FindAllStringSubmatch(attrs, -1) {
		switch strings.ToLower(a[1]) {
		case "hidden":
			return true
		case "style":
			if hidingStyle(html.UnescapeString(strings.Trim(a[2], `"'`))) {
				return true
			}
		}
	}
	return false
}

// hidingStyle reads a style as a browser does: of two values the later wins,
// unless only the earlier is important.
func hidingStyle(style string) bool {
	value, important := map[string]string{}, map[string]bool{}
	for _, declaration := range strings.Split(strings.ToLower(strings.Join(strings.Fields(style), "")), ";") {
		property, v, _ := strings.Cut(declaration, ":")
		v, marked := strings.CutSuffix(v, "!important")
		if marked || !important[property] {
			value[property], important[property] = v, marked
		}
	}
	// No height hides only what may not spill over.
	noHeight := value["max-height"] == "0" || value["max-height"] == "0px" || value["max-height"] == "0%"
	return value["display"] == "none" || value["visibility"] == "hidden" || value["opacity"] == "0" || noHeight && value["overflow"] == "hidden"
}

// closedBy is where in open the element is that an opening tag ends without its
// being closed, or -1.
func closedBy(open []string, name string) int {
	for i := len(open) - 1; i >= 0; i-- {
		if endsUnclosed(open[i], name) {
			return i
		}
		// Inline elements and these do not keep a list item or a paragraph open.
		if _, block := blockElements[open[i]]; block && open[i] != "div" && open[i] != "p" && open[i] != "address" {
			break
		}
	}
	return -1
}

// endsUnclosed reports whether an opening tag ends an element that need not be closed.
func endsUnclosed(element, name string) bool {
	switch element {
	case "p":
		_, block := blockElements[name]
		return block
	case "li", "tr":
		return name == element
	case "td", "th":
		return name == "td" || name == "th" || name == "tr"
	}
	return false
}
