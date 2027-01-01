package pdf

import (
	"bufio"
	"cmp"
	"errors"
	"io"
	"strconv"
	"strings"
)

// maxHeld is the most of an object that is held while its end is looked for. The
// old lock takes about 1 KB.
const maxHeld = 1 << 20

// errOdd is a copy that is not written as pdfium writes one.
var errOdd = errors.New("pdf: the copy is not written as expected")

// clearLock takes a copy written by pdfium from r to w, with null and spaces in
// place of the old lock: pdfium leaves its dictionary in, and the password can be
// guessed from that. Nothing else changes, nor does the place of anything. It
// goes from object to object and steps over what streams hold, where an attached
// PDF may have a lock of its own. From the first thing it does not expect on, all
// goes through as it is, which odd reports.
func clearLock(w io.Writer, r io.Reader) (odd bool, err error) {
	c := clearer{r: bufio.NewReaderSize(r, 64<<10), w: bufio.NewWriterSize(w, 64<<10)}
	err = c.objects()
	odd = errors.Is(err, errOdd)
	if odd || err == nil || errors.Is(err, io.EOF) {
		if err = c.flush(); err == nil {
			_, err = io.Copy(c.w, c.r)
		}
	}
	if err == nil {
		err = c.w.Flush()
	}
	return odd, err
}

// clearer reads a copy token by token.
type clearer struct {
	r    *bufio.Reader
	w    *bufio.Writer
	held []byte // read and not yet written
	gone int    // how much is written
}

// value is one of a dictionary: where it is, its first token and how many it has.
type value struct {
	from, to int
	token    string
	tokens   int
}

func (c *clearer) pos() int { return c.gone + len(c.held) }

func (c *clearer) flush() error {
	n, err := c.w.Write(c.held)
	c.gone += n
	c.held = c.held[:0]
	return err
}

func (c *clearer) take() (byte, error) {
	b, err := c.r.ReadByte()
	if err == nil && len(c.held) == maxHeld {
		err = c.flush()
	}
	if err == nil {
		c.held = append(c.held, b)
	}
	return b, err
}

// peek is the next byte, 0 at the end.
func (c *clearer) peek() byte {
	b, err := c.r.Peek(1)
	if err != nil {
		return 0
	}
	return b[0]
}

const (
	spaces = "\x00\t\n\f\r "
	marks  = "()<>[]{}/%"
)

// token takes the next token. Of a string it gives the bracket only.
func (c *clearer) token() (string, error) {
	b, err := c.take()
	for err == nil && strings.IndexByte(spaces, b) >= 0 {
		b, err = c.take()
	}
	if err != nil {
		return "", err
	}
	switch {
	case b == '[', b == ']':
		return string(b), nil
	case b == '(':
		for depth := 1; depth > 0 && err == nil; {
			switch b, err = c.take(); {
			case err != nil:
			case b == '\\':
				_, err = c.take()
			case b == '(':
				depth++
			case b == ')':
				depth--
			}
		}
		return "(", err
	case (b == '<' || b == '>') && c.peek() == b:
		_, err = c.take()
		return string([]byte{b, b}), err
	case b == '<':
		for b != '>' && err == nil {
			b, err = c.take()
		}
		return "<", err
	case b != '/' && strings.IndexByte(marks, b) >= 0:
		return "", errOdd
	}
	word := []byte{b}
	for next := c.peek(); strings.IndexByte(spaces+marks, next) < 0; next = c.peek() {
		if b, err = c.take(); err != nil || len(word) == maxHeld {
			return "", cmp.Or(err, errOdd)
		}
		word = append(word, b)
	}
	return string(word), nil
}

// expect takes the tokens that are to come next.
func (c *clearer) expect(tokens ...string) error {
	for _, want := range tokens {
		got, err := c.token()
		if err != nil {
			return err
		}
		if got != want {
			return errOdd
		}
	}
	return nil
}

// objects goes through all objects, up to the table that follows them.
func (c *clearer) objects() error {
	for c.peek() == '%' {
		for b := byte(0); b != '\n'; {
			var err error
			if b, err = c.take(); err != nil {
				return err
			}
		}
	}
	for {
		if err := c.flush(); err != nil {
			return err
		}
		number, err := c.token()
		if err != nil || number == "xref" {
			return err
		}
		if _, err := strconv.ParseUint(number, 10, 32); err != nil {
			return errOdd
		}
		if err := c.expect("0", "obj"); err != nil {
			return err
		}
		if err := c.object(); err != nil {
			return err
		}
	}
}

// object takes what follows "obj", up to and with "endobj".
func (c *clearer) object() error {
	var whole value
	entries := map[string]*value{} // not those of the dictionaries inside it
	var entry *value
	for depth := 0; ; {
		token, err := c.token()
		if err != nil {
			return err
		}
		if depth == 0 && token == "endobj" {
			if whole.token == "<<" && isLock(entries) {
				return c.blank(whole)
			}
			return nil
		}
		if depth == 0 && token == "stream" {
			return c.stream(entries)
		}
		if token == ">>" || token == "]" {
			depth--
		}
		switch {
		case depth < 0:
			return errOdd
		case depth == 0:
			whole.add(c.pos(), token)
		case depth == 1 && token[0] == '/' && (entry == nil || entry.tokens > 0):
			entry = &value{}
			entries[token] = entry
		case entry != nil:
			entry.add(c.pos(), token)
		}
		if token == "<<" || token == "[" {
			depth++
		}
	}
}

// add adds the token that ends at to.
func (v *value) add(to int, token string) {
	if v.tokens == 0 {
		v.token, v.from = token, to-len(token)
	}
	v.to = to
	v.tokens++
}

// isLock reports whether a dictionary is what the standard way to lock a PDF
// keeps (ISO 32000-2, 7.6.4.2).
func isLock(entries map[string]*value) bool {
	for _, key := range []string{"/Filter", "/V", "/R", "/P", "/O", "/U"} {
		if entries[key] == nil {
			return false
		}
	}
	return entries["/Filter"].token == "/Standard"
}

// stream takes the rest of a stream object from its data on.
func (c *clearer) stream(entries map[string]*value) error {
	// The trailer of a file without a table is such a dictionary, and pdfium
	// writes it out with the objects.
	if kind, lock := entries["/Type"], entries["/Encrypt"]; kind != nil && kind.token == "/XRef" && lock != nil && lock.token == "<<" {
		if err := c.blank(*lock); err != nil {
			return err
		}
	}
	length := entries["/Length"]
	if length == nil || length.tokens != 1 {
		return errOdd
	}
	n, err := strconv.ParseUint(length.token, 10, 31)
	if err != nil {
		return errOdd
	}
	for _, want := range []byte("\r\n") {
		if b, err := c.take(); err != nil || b != want {
			return cmp.Or(err, errOdd)
		}
	}
	if err := c.flush(); err != nil {
		return err
	}
	if _, err := io.CopyN(c.w, c.r, int64(n)); err != nil {
		return err
	}
	c.gone += int(n)
	return c.expect("endstream", "endobj")
}

// blank puts null and spaces in place of a dictionary.
func (c *clearer) blank(v value) error {
	if v.from < c.gone {
		return errOdd
	}
	at := c.held[v.from-c.gone : v.to-c.gone]
	copy(at, "null"+strings.Repeat(" ", len(at)))
	return nil
}
