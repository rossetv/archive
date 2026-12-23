package mail

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"html"
	"io"
	"regexp"
	"strings"
	"unicode"
)

const (
	// maxHeldText is how many characters of a held message's words are shown.
	maxHeldText = 20_000
	// maxTextSource is how much of each kind of text part is read to find them.
	maxTextSource = 2 << 20
)

// HeldText returns the words of a held message as plain text, from its plain
// text parts or else its HTML without the markup. They are a stranger's: show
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
	var plain, markup textSource
	w := walked{text: func(mediaType string, r io.Reader) {
		if mediaType == "text/html" {
			markup.add(r)
		} else {
			plain.add(r)
		}
	}}
	if err := w.walk(e, 0, 0, func(attachment, io.Reader) error { return nil }); err != nil {
		return "", false, err
	}
	if read.err != nil {
		return "", false, read.err
	}
	text, cut = tidy(plain.buf.String())
	if text != "" {
		return text, cut || plain.cut, nil
	}
	text, cut = tidy(htmlText(markup.buf.String()))
	return text, cut || markup.cut, nil
}

// textSource gathers the parts of one kind, up to maxTextSource.
type textSource struct {
	buf bytes.Buffer
	cut bool
}

func (t *textSource) add(r io.Reader) {
	if t.buf.Len() > 0 {
		t.buf.WriteString("\n\n")
	}
	room := int64(max(maxTextSource-t.buf.Len(), 0))
	// A part that breaks off is shown as far as it goes.
	_, _ = io.Copy(&t.buf, io.LimitReader(r, room))
	if n, _ := r.Read(make([]byte, 1)); n > 0 {
		t.cut = true
	}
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
	tagAttribute = regexp.MustCompile(`([^\s=/"'>]+)(?:\s*=\s*("[^"]*"|'[^']*'|[^\s"'>]+))?`)
	hidingStyle  = regexp.MustCompile(`(?:^|;)(?:display:none|visibility:hidden|(?:max-height|opacity):0(?:px|%)?)(?:!important)?(?:;|$)`)
)

// Elements whose content is not text to read, and may hold "<".
var rawElements = map[string]bool{"script": true, "style": true, "title": true, "iframe": true, "noscript": true, "noembed": true, "noframes": true, "xmp": true}

var voidElements = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}

// Elements that start on a line of their own; those marked true are set apart by a blank one.
var blockElements = map[string]bool{"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"blockquote": true, "address": false, "article": false, "aside": false, "body": false, "caption": false, "center": false,
	"dd": false, "div": false, "dl": false, "dt": false, "figure": false, "footer": false, "header": false, "hr": false,
	"li": false, "nav": false, "ol": false, "pre": false, "section": false, "table": false, "tr": false, "ul": false}

// htmlText is what an HTML document says, without tags, scripts, styles or what
// its own markup hides. It is not a sanitiser: the result is text, never HTML.
func htmlText(src string) string {
	var b strings.Builder
	var hidden string // the element whose content is being left out
	depth, pre := 0, 0
	say := func(s string) {
		if hidden != "" {
			return
		}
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
			_, src, _ = strings.Cut(rest, "-->")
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
		opens := !closing && !voidElements[name] && !strings.HasSuffix(attrs, "/")
		if opens && rawElements[name] {
			src = src[closer(src, name):]
			continue
		}
		if hidden != "" {
			switch {
			case endsUnclosed(hidden, name, closing):
				hidden = ""
			case name != hidden:
				continue
			case closing:
				if depth--; depth == 0 {
					hidden = ""
				}
				continue
			default:
				if opens {
					depth++
				}
				continue
			}
		}
		if opens && hides(name, attrs) {
			hidden, depth = name, 1
			continue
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
	return b.String()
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
	if name == "head" || name == "template" || name == "svg" {
		return true
	}
	for _, a := range tagAttribute.FindAllStringSubmatch(attrs, -1) {
		switch strings.ToLower(a[1]) {
		case "hidden":
			return true
		case "style":
			style := strings.ToLower(strings.Join(strings.Fields(html.UnescapeString(strings.Trim(a[2], `"'`))), ""))
			if hidingStyle.MatchString(style) {
				return true
			}
		}
	}
	return false
}

// endsUnclosed reports whether a tag ends a hidden element that need not be closed.
func endsUnclosed(hidden, name string, closing bool) bool {
	_, block := blockElements[name]
	switch hidden {
	case "head":
		return !closing && name == "body"
	case "p":
		if closing {
			return name != "p" && block
		}
		return block
	case "li":
		return !closing && name == "li" || closing && (name == "ul" || name == "ol")
	case "tr":
		return !closing && name == "tr" || closing && name == "table"
	case "td", "th":
		return !closing && (name == "td" || name == "th" || name == "tr") || closing && (name == "tr" || name == "table")
	}
	return false
}
