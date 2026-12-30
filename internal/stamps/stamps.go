// Package stamps hashes a PDF without the dates and IDs that a website writes
// afresh on every download, so that two downloads of one document match.
//
// A match means the second file is refused, so the hash covers every byte of
// the file but these, for each of which it takes what the byte says:
//
//   - The stamps: the dates of the Info dictionary and of the catalog's
//     metadata, and the trailer's ID. Each is left out only where the file's
//     own structure leads to it and in the plain form of a date or an ID. Its
//     kind and length count.
//   - The compressed data of the parts that can hold stamps (object streams,
//     the metadata, cross-reference streams): what it unpacks to counts.
//   - The numbers that move with the size of those parts: the offsets, for
//     which the place they lead to counts, and the lengths, which are checked.
//
// Two files with the same hash thus differ in nothing but the stamps and in how
// those parts are compressed. That a stamp shows nowhere else, on a page say,
// holds for a reader that takes the file's structure as this package does. So a
// file gets no hash where readers are known to part ways, or where one might
// repair it and could then find objects that this package never read.
package stamps

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
)

// Version marks the rules a hash was made by. Raise it with any change to them,
// so that hashes made by different rules never match.
const Version = 2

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

// The kinds of span that are not a stamp. Kinds keep a creation date from
// passing for a change date of the same length in the same place.
const (
	asIs     byte = '='
	pointer  byte = '>' // an offset, or a whole cross-reference section
	length   byte = '#'
	unpacked byte = 'Z'
)

// span is a part of the file for which something else is hashed.
type span struct {
	kind     byte
	off, len int64
	same     []byte  // hashed for it
	to       []int64 // offsets, hashed as the places they lead to
}

// stamp is the span of a masked value, of which the length is hashed.
func stamp(kind byte, off, n int64) span {
	return span{kind: kind, off: off, len: n, same: binary.BigEndian.AppendUint64(nil, uint64(n))} //nolint:gosec // never negative
}

var (
	pdfDate = regexp.MustCompile(`^D:\d{4}(\d\d){0,5}([Zz+-](\d\d'?){0,2})?$`)
	xmpDate = regexp.MustCompile(`^\d{4}(-\d\d(-\d\d(T\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d)?)?)?)?$`)
	hexID   = regexp.MustCompile(`^[0-9A-Fa-f]+$`)
	xmpID   = regexp.MustCompile(`^[A-Za-z0-9:._+/=-]+$`)
)

// Hash returns the stored form of the file's hash, or None where there is none.
// The error is only ever a failure to read the file.
func Hash(r io.ReaderAt, size int64) (string, error) {
	f := &file{r: r, size: size}
	sum, err := f.hash()
	if f.failed != nil {
		return None, f.failed
	}
	if err != nil {
		return None, nil
	}
	return None + hex.EncodeToString(sum), nil
}

func (f *file) hash() ([]byte, error) {
	head, err := f.bytes(0, 5)
	if err != nil || string(head) != "%PDF-" {
		return nil, errDoubt
	}
	x, err := f.readXref()
	if err != nil {
		return nil, err
	}
	if err := f.readObjects(x); err != nil {
		return nil, err
	}
	return f.sum()
}

// mask adds stamps to the spans.
func (f *file) mask(stamps ...span) error {
	for _, s := range stamps {
		if f.masked += s.len; f.masked > maxMasked {
			return errDoubt
		}
		f.spans = append(f.spans, s)
	}
	return nil
}

// sum hashes the bytes between the spans and what stands for each span.
func (f *file) sum() ([]byte, error) {
	slices.SortFunc(f.spans, func(a, b span) int { return int(a.off - b.off) })
	h := sha256.New()
	at := int64(0)
	for _, s := range f.spans {
		if s.off < at {
			return nil, errDoubt
		}
		if err := f.asIs(h, at, s.off-at); err != nil {
			return nil, err
		}
		at = s.off + s.len
		part(h, s.kind, int64(len(s.same)))
		_, _ = h.Write(s.same)
		part(h, s.kind, int64(len(s.to)))
		for _, off := range s.to {
			index, from, err := f.place(off)
			if err != nil {
				return nil, err
			}
			part(h, pointer, int64(index))
			part(h, pointer, from)
		}
	}
	if err := f.asIs(h, at, f.size-at); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

func (f *file) asIs(h hash.Hash, off, n int64) error {
	part(h, asIs, n)
	if _, err := io.CopyN(h, f.from(off, n), n); err != nil {
		return errDoubt
	}
	return nil
}

func part(h hash.Hash, kind byte, n int64) {
	_, _ = h.Write(binary.BigEndian.AppendUint64([]byte{kind}, uint64(n))) //nolint:gosec // never negative
}

// place says which stretch between two spans an offset is in, and how far in.
// That is the same in two files that differ only in what the spans hold.
func (f *file) place(off int64) (index int, from int64, err error) {
	i := sort.Search(len(f.spans), func(i int) bool { return f.spans[i].off+f.spans[i].len > off })
	if off < 0 || off > f.size || i < len(f.spans) && off > f.spans[i].off {
		return 0, 0, errDoubt
	}
	if i == 0 {
		return 0, off, nil
	}
	return i, off - f.spans[i-1].off - f.spans[i-1].len, nil
}

// maskID masks the two halves of a trailer's ID.
func (f *file) maskID(trailer dict) error {
	id := trailer["ID"]
	if len(id) != 4 || id[0].kind != tArrayOpen {
		return nil
	}
	for _, t := range id[1:3] {
		off, n := t.at+1, t.end-t.at-2
		if n < 1 || n > 2*maxID {
			continue
		}
		b, err := f.bytes(off, n)
		if err != nil {
			return err
		}
		s := stamp('I', off, n)
		switch {
		case t.kind == tHex && n <= maxID && hexID.Match(b):
		case t.kind == tString && literalLen(b) <= maxID/2:
			// How many bytes need an escape differs from ID to ID.
			s = stamp('i', off, literalLen(b))
			s.len = n
		default:
			continue
		}
		if err := f.mask(s); err != nil {
			return err
		}
	}
	return nil
}

// literalLen counts the bytes that the inside of a literal string stands for.
func literalLen(b []byte) int64 {
	n := int64(0)
	for i := 0; i < len(b); n++ {
		c := b[i]
		i++
		if c != '\\' || i == len(b) {
			continue
		}
		c = b[i]
		i++
		for more := 0; more < 2 && c >= '0' && c <= '7' && i < len(b) && b[i] >= '0' && b[i] <= '7'; more++ {
			i++
		}
	}
	return n
}

// maskInfo masks the two dates of the Info dictionary.
func (o *objects) maskInfo() error {
	for _, key := range []struct {
		name string
		kind byte
	}{{"CreationDate", 'C'}, {"ModDate", 'M'}} {
		v := o.dates[key.name]
		var date spot
		if num, gen, ok := v.ref(); ok {
			// Nothing refers to Info, so a date that only Info refers to shows on no page.
			if gen == o.x.entries[num].generation() && o.refs[num] == 1 {
				date = o.strings[num]
			}
		} else if len(v) == 1 && v[0].kind == tString {
			date = spot{o.datesIn, v[0].at, v[0].end}
		}
		if date.in == nil || date.end-date.at-2 > maxDate {
			continue
		}
		s := stamp(key.kind, date.at+1, date.end-date.at-2)
		b, err := date.in.bytes(s.off, s.len)
		if err != nil {
			return err
		}
		if !pdfDate.Match(b) {
			continue
		}
		if err := date.in.mask(s); err != nil {
			return err
		}
	}
	return nil
}

// maskXMP masks the stamps in the catalog's metadata packet, if it is one.
func (f *file) maskXMP(x *xref, num, gen int64) error {
	o, err := f.object(x, num, gen)
	if err != nil || o.dict["Subtype"].name() != "XML" || o.size > maxXMP {
		return err
	}
	data, err := f.bytes(o.start, o.size)
	if err != nil {
		return err
	}
	filter, packed := o.dict["Filter"]
	if !packed {
		if spans, err := xmpSpans(data, o.start); err == nil {
			return f.mask(spans...)
		}
		return nil
	}
	in, rest, err := unpack(filter, data, maxXMP)
	if _, predicted := o.dict["DecodeParms"]; err != nil || predicted {
		return nil // hashed as it stands
	}
	spans, err := xmpSpans(in, 0)
	if err != nil {
		return nil
	}
	inner := &file{r: bytes.NewReader(in), size: int64(len(in))}
	if err := inner.mask(spans...); err != nil {
		return err
	}
	return f.replace(o, inner, rest)
}

// replace has what a stream unpacks to hashed in place of its data. Bytes left
// over after the compressed data count too.
func (f *file) replace(o object, inner *file, rest []byte) error {
	sum, err := inner.sum()
	if err != nil {
		return err
	}
	f.spans = append(f.spans, span{kind: unpacked, off: o.start, len: o.size, same: append(sum, rest...)})
	f.maskLength(o.dict)
	return nil
}

// maskLength leaves out a length that was found to be right. One that stands
// in an object of its own counts.
func (f *file) maskLength(d dict) {
	if v := d["Length"]; len(v) == 1 {
		f.spans = append(f.spans, span{kind: length, off: v[0].at, len: v[0].end - v[0].at})
	}
}
