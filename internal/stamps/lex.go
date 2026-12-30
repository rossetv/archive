package stamps

import (
	"bufio"
	"bytes"
	"io"
	"strconv"
	"strings"
)

const (
	maxDict   = 1 << 20 // bytes of one dictionary
	maxTokens = 1 << 16 // tokens of one dictionary
	maxWord   = 256
)

// file reads the PDF in pieces and remembers a failure to read it.
type file struct {
	r      io.ReaderAt
	size   int64
	failed error
}

func (f *file) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.r.ReadAt(p, off)
	if err != nil && err != io.EOF && f.failed == nil {
		f.failed = err
	}
	return n, err
}

// from reads at most n bytes starting at off.
func (f *file) from(off, n int64) io.Reader {
	return io.NewSectionReader(f, off, min(n, f.size-off))
}

func (f *file) bytes(off, n int64) ([]byte, error) {
	if off < 0 || n < 0 || off > f.size-n {
		return nil, errDoubt
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(f.from(off, n), b); err != nil {
		return nil, errDoubt
	}
	return b, nil
}

// without fails if any of the names is anywhere in the file.
func (f *file) without(names ...string) error {
	const keep = 16 // longer than any name
	buf := make([]byte, 64<<10)
	r := f.from(0, f.size)
	have := 0
	for {
		n, err := r.Read(buf[have:])
		have += n
		for _, name := range names {
			if holds(buf[:have], name, err == io.EOF) {
				return errDoubt
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errDoubt
		}
		if have > keep {
			have = copy(buf, buf[have-keep:have])
		}
	}
}

// holds says whether data has the name, whole: in compressed data its bytes
// turn up by chance with others after them. Unless data ends the file, a name
// at its very end is judged with the next piece.
func holds(data []byte, name string, ended bool) bool {
	for {
		i := bytes.Index(data, []byte(name))
		if i < 0 {
			return false
		}
		data = data[i+len(name):]
		if len(data) == 0 {
			return ended
		}
		if isSpace(data[0]) || isDelimiter(data[0]) {
			return true
		}
	}
}

// onlyReferencedAt fails if "num gen R" stands anywhere but at the allowed
// places. Searching is safe here: it only ever takes the hash away.
func (f *file) onlyReferencedAt(num, gen int64, allowed map[int64]bool) error {
	r := bufio.NewReader(f.from(0, f.size))
	type word struct {
		at    int64
		value int64 // -1 when not a number
	}
	none := word{value: -1}
	before, last := none, none
	var text []byte
	var at, start int64
	for {
		c, err := r.ReadByte()
		ended := err == io.EOF
		if err != nil && !ended {
			return errDoubt
		}
		if !ended && !isSpace(c) && !isDelimiter(c) {
			if len(text) == 0 {
				start = at
			}
			if len(text) < 24 {
				text = append(text, c)
			}
			at++
			continue
		}
		if len(text) > 0 {
			if string(text) == "R" && before.value == num && last.value == gen && !allowed[before.at] {
				return errDoubt
			}
			w := word{at: start, value: -1}
			if n, ok := number(string(text)); ok {
				w.value = n
			}
			before, last = last, w
			text = text[:0]
		}
		if ended {
			return nil
		}
		if isDelimiter(c) {
			before, last = none, none
		}
		at++
	}
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isDelimiter(c byte) bool { return strings.IndexByte("()<>[]{}/%", c) >= 0 }

// number reads a whole number without sign.
func number(s string) (int64, bool) {
	if len(s) == 0 || len(s) > 18 || s[0] < '0' || s[0] > '9' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

type kind byte

const (
	tBad kind = iota // the end, or anything that is not PDF
	tWord
	tName
	tString
	tHex
	tDictOpen
	tDictClose
	tArrayOpen
	tArrayClose
)

type token struct {
	kind    kind
	at, end int64  // in the file
	text    string // of a word or a name
}

type lexer struct {
	r    *bufio.Reader
	pos  int64
	back []token // tokens put back, the next one last
}

func (f *file) lexer(off, limit int64) (*lexer, error) {
	if off < 0 || off >= f.size {
		return nil, errDoubt
	}
	return &lexer{r: bufio.NewReader(f.from(off, limit)), pos: off}, nil
}

func (l *lexer) byte() (byte, bool) {
	c, err := l.r.ReadByte()
	if err != nil {
		return 0, false
	}
	l.pos++
	return c, true
}

func (l *lexer) peek() byte {
	b, err := l.r.Peek(1)
	if err != nil {
		return 0
	}
	return b[0]
}

func (l *lexer) next() token {
	if n := len(l.back); n > 0 {
		t := l.back[n-1]
		l.back = l.back[:n-1]
		return t
	}
	var c byte
	for {
		var ok bool
		if c, ok = l.byte(); !ok {
			return token{}
		}
		if c == '%' {
			for ok && c != '\n' && c != '\r' {
				c, ok = l.byte()
			}
			continue
		}
		if !isSpace(c) {
			break
		}
	}
	t := token{at: l.pos - 1}
	switch c {
	case '(':
		t.kind = l.literal()
	case '<':
		if l.peek() == '<' {
			l.byte()
			t.kind = tDictOpen
			break
		}
		for {
			c, ok := l.byte()
			if !ok {
				return token{}
			}
			if c == '>' {
				break
			}
		}
		t.kind = tHex
	case '>':
		if c, ok := l.byte(); ok && c == '>' {
			t.kind = tDictClose
		}
	case '[':
		t.kind = tArrayOpen
	case ']':
		t.kind = tArrayClose
	case '/':
		t.kind = tName
		t.text = l.word(nil)
	case ')', '{', '}':
	default:
		t.kind = tWord
		t.text = l.word([]byte{c})
	}
	if len(t.text) > maxWord {
		return token{}
	}
	t.end = l.pos
	return t
}

func (l *lexer) word(b []byte) string {
	for len(b) <= maxWord {
		c := l.peek()
		if isSpace(c) || isDelimiter(c) {
			break
		}
		l.byte()
		b = append(b, c)
	}
	return string(b)
}

// literal reads past a string in parentheses, which may hold more of them.
func (l *lexer) literal() kind {
	for depth := 1; depth > 0; {
		c, ok := l.byte()
		switch {
		case !ok:
			return tBad
		case c == '\\':
			l.byte()
		case c == '(':
			depth++
		case c == ')':
			depth--
		}
	}
	return tString
}

// value is the tokens of one value of a dictionary.
type value []token

func (v value) name() string {
	if len(v) == 1 && v[0].kind == tName {
		return v[0].text
	}
	return ""
}

func (v value) number() (int64, bool) {
	if len(v) != 1 || v[0].kind != tWord {
		return 0, false
	}
	return number(v[0].text)
}

func (v value) ref() (num, gen int64, ok bool) {
	if len(v) != 3 || v[2].text != "R" {
		return 0, 0, false
	}
	num, a := number(v[0].text)
	gen, b := number(v[1].text)
	return num, gen, a && b
}

type dict map[string]value

// dict reads a dictionary, counting depth instead of recursing into it.
func (l *lexer) dict() (dict, error) {
	if l.next().kind != tDictOpen {
		return nil, errDoubt
	}
	d := dict{}
	total := 0
	for {
		key := l.next()
		if key.kind == tDictClose {
			return d, nil
		}
		name, ok := unescape(key.text)
		if _, twice := d[name]; key.kind != tName || !ok || twice {
			return nil, errDoubt
		}
		v, err := l.value(maxTokens - total)
		if err != nil {
			return nil, err
		}
		total += len(v) + 1
		d[name] = v
	}
}

func (l *lexer) value(room int) (value, error) {
	var v value
	var open []kind // what closes each bracket still open
	for {
		t := l.next()
		if len(v) >= room {
			return nil, errDoubt
		}
		v = append(v, t)
		switch t.kind {
		case tBad:
			return nil, errDoubt
		case tDictOpen:
			open = append(open, tDictClose)
		case tArrayOpen:
			open = append(open, tArrayClose)
		case tDictClose, tArrayClose:
			if len(open) == 0 || open[len(open)-1] != t.kind {
				return nil, errDoubt
			}
			open = open[:len(open)-1]
		}
		if len(open) == 0 {
			break
		}
	}
	// A number may turn out to be the start of a reference.
	if _, ok := v.number(); ok {
		gen := l.next()
		if _, ok := (value{gen}).number(); !ok {
			l.back = append(l.back, gen)
			return v, nil
		}
		r := l.next()
		if r.kind != tWord || r.text != "R" {
			l.back = append(l.back, r, gen)
			return v, nil
		}
		v = append(v, gen, r)
	}
	return v, nil
}

// unescape undoes the #xx of a name.
func unescape(s string) (string, bool) {
	if !strings.Contains(s, "#") {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '#' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		n, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", false
		}
		b.WriteByte(byte(n))
		i += 2
	}
	return b.String(), true
}
