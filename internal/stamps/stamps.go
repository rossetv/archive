// Package stamps hashes a PDF without the dates and IDs that a website writes
// afresh on every download, so that two downloads of one document match.
//
// A match means the second file is refused, so whatever is in doubt gives no
// hash. A value is masked only where the file's own structure leads to it, and
// only when it has the plain form of a date or an ID.
package stamps

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
)

// Version marks the rules a hash was made by. Raise it with any change to them,
// so that hashes made by different rules never match.
const Version = 1

// None is what a file without a hash is stored as. It matches nothing.
var None = strconv.Itoa(Version) + ":"

const (
	maxDate   = 40
	maxID     = 128
	maxMasked = 512
	maxXMP    = 1 << 20
)

// errDoubt is every reason for giving no hash.
var errDoubt = errors.New("stamps: not sure")

// span is one masked value. Kinds keep a creation date from passing for a
// change date of the same length in the same place.
type span struct {
	kind     byte
	off, len int64
}

var (
	pdfDate = regexp.MustCompile(`^D:\d{4}(\d\d){0,5}([Zz+-](\d\d'?){0,2})?$`)
	xmpDate = regexp.MustCompile(`^\d{4}(-\d\d(-\d\d(T\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d)?)?)?)?$`)
	hexID   = regexp.MustCompile(`^[0-9A-Fa-f]+$`)
	xmpID   = regexp.MustCompile(`^[A-Za-z0-9:._-]+$`)
)

// Hash returns the stored form of the file's hash, or None where there is none.
// The error is only ever a failure to read the file.
//
// Known limits: script or a form of the XFA kind that sits inside a compressed
// object stream, or whose name is written with escapes, is not seen; nor is a
// reference to the Info dictionary from inside a compressed object stream.
func Hash(r io.ReaderAt, size int64) (string, error) {
	f := &file{r: r, size: size}
	sum, err := f.hash()
	if f.failed != nil {
		return None, f.failed
	}
	if err != nil {
		return None, nil
	}
	return None + sum, nil
}

func (f *file) hash() (string, error) {
	head, err := f.bytes(0, 5)
	if err != nil || string(head) != "%PDF-" {
		return "", errDoubt
	}
	// A signed file must stay as it is, and a script may print the file's own
	// dates on a page. Searching is safe here: it only ever takes the hash away.
	if err := f.without("/ByteRange", "/JavaScript", "/JS", "/XFA"); err != nil {
		return "", err
	}
	x, err := f.readXref()
	if err != nil {
		return "", err
	}
	var spans []span
	for _, trailer := range x.trailers {
		if err := f.maskID(trailer, &spans); err != nil {
			return "", err
		}
	}
	if err := f.maskInfo(x, &spans); err != nil {
		return "", err
	}
	if err := f.maskXMP(x, &spans); err != nil {
		return "", err
	}
	return f.sum(spans)
}

// sum hashes every byte outside the spans, then the spans themselves.
func (f *file) sum(spans []span) (string, error) {
	slices.SortFunc(spans, func(a, b span) int { return int(a.off - b.off) })
	h := sha256.New()
	var at, masked int64
	var list []byte
	for _, s := range spans {
		masked += s.len
		if s.off < at || masked > maxMasked {
			return "", errDoubt
		}
		if _, err := io.CopyN(h, f.from(at, s.off-at), s.off-at); err != nil {
			return "", errDoubt
		}
		at = s.off + s.len
		list = append(list, s.kind)
		list = binary.BigEndian.AppendUint64(list, uint64(s.off))
		list = binary.BigEndian.AppendUint64(list, uint64(s.len))
	}
	if _, err := io.CopyN(h, f.from(at, f.size-at), f.size-at); err != nil {
		return "", errDoubt
	}
	data := h.Sum(nil)
	total := sha256.Sum256(append(data, list...))
	return hex.EncodeToString(total[:]), nil
}

// maskString masks the inside of a string token, which must match form.
func (f *file) maskString(t token, kind byte, form *regexp.Regexp, limit int64, spans *[]span) error {
	off, n := t.at+1, t.end-t.at-2
	if n < 1 || n > limit {
		return errDoubt
	}
	b, err := f.bytes(off, n)
	if err != nil || !form.Match(b) {
		return errDoubt
	}
	*spans = append(*spans, span{kind, off, n})
	return nil
}

func (f *file) maskID(trailer dict, spans *[]span) error {
	id, ok := trailer["ID"]
	if !ok {
		return nil
	}
	if len(id) != 4 || id[0].kind != tArrayOpen || id[1].kind != tHex || id[2].kind != tHex || id[3].kind != tArrayClose {
		return errDoubt
	}
	for _, t := range id[1:3] {
		if err := f.maskString(t, 'I', hexID, maxID, spans); err != nil {
			return err
		}
	}
	return nil
}

// maskInfo masks the two dates of the newest trailer's Info dictionary.
func (f *file) maskInfo(x *xref, spans *[]span) error {
	v, ok := x.trailers[0]["Info"]
	if !ok {
		return nil
	}
	num, gen, ok := v.ref()
	if !ok {
		return errDoubt
	}
	// Were the dictionary also used as something else, its dates might show.
	allowed := map[int64]bool{}
	for _, trailer := range x.trailers {
		if other := trailer["Info"]; len(other) > 0 {
			allowed[other[0].at] = true
		}
	}
	if err := f.onlyReferencedAt(num, gen, allowed); err != nil {
		return err
	}
	info, l, err := f.object(x, num, gen)
	if err != nil {
		return err
	}
	if t := l.next(); t.kind != tWord || t.text != "endobj" {
		return errDoubt
	}
	for _, key := range []struct {
		name string
		kind byte
	}{{"CreationDate", 'C'}, {"ModDate", 'M'}} {
		v, ok := info[key.name]
		if !ok {
			continue
		}
		if len(v) != 1 || v[0].kind != tString {
			return errDoubt
		}
		if err := f.maskString(v[0], key.kind, pdfDate, maxDate, spans); err != nil {
			return err
		}
	}
	return nil
}

// maskXMP masks the stamps in the catalog's metadata packet. Where the packet
// cannot be read as it stands (compressed, or behind a catalog that is), nothing
// in it is masked, so a difference there still changes the hash.
func (f *file) maskXMP(x *xref, spans *[]span) error {
	num, gen, ok := x.trailers[0]["Root"].ref()
	if !ok {
		return errDoubt
	}
	if x.entries[num].kind == compressed {
		return nil
	}
	catalog, _, err := f.object(x, num, gen)
	if err != nil {
		return err
	}
	v, ok := catalog["Metadata"]
	if !ok {
		return nil
	}
	if num, gen, ok = v.ref(); !ok {
		return errDoubt
	}
	meta, l, err := f.object(x, num, gen)
	if err != nil {
		return err
	}
	if _, ok := meta["Filter"]; ok || meta["Subtype"].name() != "XML" {
		return nil
	}
	data, start, err := f.stream(meta, l, maxXMP)
	if err != nil {
		return err
	}
	return xmpSpans(data, start, spans)
}

var xmpStamps = map[string]struct {
	kind  byte
	form  *regexp.Regexp
	limit int
}{
	"xmp:CreateDate":   {'c', xmpDate, maxDate},
	"xmp:ModifyDate":   {'m', xmpDate, maxDate},
	"xmp:MetadataDate": {'d', xmpDate, maxDate},
	"xmpMM:DocumentID": {'D', xmpID, maxID},
	"xmpMM:InstanceID": {'n', xmpID, maxID},
}

// xmpSpans reads the packet tag by tag, so that a title or a comment that only
// quotes a stamp's name is never masked. base is where data starts in the file.
func xmpSpans(data []byte, base int64, spans *[]span) error {
	mask := func(name string, from, to int) error {
		s, ok := xmpStamps[name]
		if !ok {
			return nil
		}
		if to-from > s.limit || !s.form.Match(data[from:to]) {
			return errDoubt
		}
		*spans = append(*spans, span{s.kind, base + int64(from), int64(to - from)})
		return nil
	}
	i := 0
	// past moves i to just after the next end.
	past := func(end string) bool {
		n := bytes.Index(data[i:], []byte(end))
		if n < 0 {
			return false
		}
		i += n + len(end)
		return true
	}
	space := func() {
		for i < len(data) && isSpace(data[i]) {
			i++
		}
	}
	name := func() string {
		from := i
		for i < len(data) && !isSpace(data[i]) && data[i] != '=' && data[i] != '>' && data[i] != '/' && data[i] != '<' {
			i++
		}
		return string(data[from:i])
	}
	for past("<") {
		rest := data[i:]
		var end string
		switch {
		case bytes.HasPrefix(rest, []byte("!--")):
			end = "-->"
		case bytes.HasPrefix(rest, []byte("![CDATA[")):
			end = "]]>"
		case bytes.HasPrefix(rest, []byte("?")):
			end = "?>"
		case bytes.HasPrefix(rest, []byte("!")):
			return errDoubt
		case bytes.HasPrefix(rest, []byte("/")):
			end = ">"
		}
		if end != "" {
			if !past(end) {
				return errDoubt
			}
			continue
		}
		element := name()
		if element == "" {
			return errDoubt
		}
		for {
			space()
			if i >= len(data) {
				return errDoubt
			}
			if data[i] == '>' || data[i] == '/' {
				break
			}
			attribute := name()
			space()
			if attribute == "" || i >= len(data) || data[i] != '=' {
				return errDoubt
			}
			i++
			space()
			if i >= len(data) || data[i] != '"' && data[i] != '\'' {
				return errDoubt
			}
			quote := string(data[i])
			i++
			from := i
			if !past(quote) {
				return errDoubt
			}
			if err := mask(attribute, from, i-1); err != nil {
				return err
			}
		}
		if data[i] == '/' {
			if i+1 >= len(data) || data[i+1] != '>' {
				return errDoubt
			}
			i += 2
			continue
		}
		i++
		if _, ok := xmpStamps[element]; !ok {
			continue
		}
		from := i
		if !past("<") || !bytes.HasPrefix(data[i:], []byte("/"+element+">")) {
			return errDoubt
		}
		i--
		if err := mask(element, from, i); err != nil {
			return err
		}
	}
	return nil
}
