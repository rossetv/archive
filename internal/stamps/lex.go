package stamps

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

const (
	maxObject = 4 << 20 // bytes of one object, without its stream
	maxTokens = 1 << 17 // tokens of one object
	maxWord   = 256
)

// file reads a PDF, or what an object of one unpacks to, in pieces. It gathers
// the spans that are not hashed as they stand, and remembers a failure to read.
type file struct {
	r      io.ReaderAt
	size   int64
	failed error
	spans  []span
	masked int64 // bytes of the stamps among the spans
	read   int64 // bytes of the sections and objects read, each time counted
}

// spend counts what was read. An object is read twice at most, and with each
// stream its length, so only parts that share their bytes take more than this.
func (f *file) spend(n int64) error {
	if f.read += n; f.read > 3*f.size {
		return errDoubt
	}
	return nil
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

const whiteSpace = " \n\r\t\f\x00"

func isSpace(c byte) bool { return strings.IndexByte(whiteSpace, c) >= 0 }

func isDelimiter(c byte) bool { return strings.IndexByte("()<>[]{}/%", c) >= 0 }

// headers counts the places, in strings and streams too, that a reader which
// searches the file may take for the start of an object: "obj" after a space.
func (f *file) headers() (int, error) {
	r := bufio.NewReader(f.from(0, f.size))
	n := 0
	for last := [4]byte{}; ; {
		c, err := r.ReadByte()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return 0, errDoubt
		}
		last = [4]byte{last[1], last[2], last[3], c}
		if string(last[1:]) == "obj" && (last[0] <= ' ' || last[0] == 0x80 || last[0] == 0xFF) {
			n++
		}
	}
}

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
	// Some readers take these two bytes for spaces.
	if len(t.text) > maxWord || strings.IndexByte(t.text, 0x80) >= 0 || strings.IndexByte(t.text, 0xFF) >= 0 {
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
	if len(v) != 3 || v[0].kind != tWord || v[1].kind != tWord || v[2].kind != tWord || v[2].text != "R" {
		return 0, 0, false
	}
	num, a := number(v[0].text)
	gen, b := number(v[1].text)
	return num, gen, a && b
}

type dict map[string]value

// dict takes a dictionary apart. A key that is there twice is in doubt.
func (v value) dict() (dict, error) {
	if len(v) < 2 || v[0].kind != tDictOpen {
		return nil, errDoubt
	}
	d := dict{}
	for rest := v[1 : len(v)-1]; len(rest) > 0; {
		name, ok := unescape(rest[0].text)
		if _, twice := d[name]; rest[0].kind != tName || !ok || twice || len(rest) < 2 {
			return nil, errDoubt
		}
		n := rest[1:].first()
		d[name], rest = rest[1:1+n], rest[1+n:]
	}
	return d, nil
}

// first counts the tokens of the first value, whose brackets are known to match.
func (v value) first() int {
	if len(v) >= 3 {
		if _, _, ok := v[:3].ref(); ok {
			return 3
		}
	}
	depth := 0
	for i, t := range v {
		switch t.kind {
		case tDictOpen, tArrayOpen:
			depth++
		case tDictClose, tArrayClose:
			depth--
		}
		if depth == 0 {
			return i + 1
		}
	}
	return len(v)
}

func (v value) end() int64 { return v[len(v)-1].end }

func (l *lexer) dict() (dict, int64, error) {
	v, err := l.value()
	if err != nil {
		return nil, 0, err
	}
	d, err := v.dict()
	return d, v.end(), err
}

// value reads one value, counting depth instead of recursing into it.
func (l *lexer) value() (value, error) {
	var v value
	var open []kind // what closes each bracket still open
	for {
		t := l.next()
		if len(v) == maxTokens {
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
