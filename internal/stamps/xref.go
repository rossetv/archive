package stamps

import (
	"bytes"
	"compress/zlib"
	"io"
	"regexp"
)

const (
	maxSections = 64
	maxEntries  = 1 << 19
	maxTable    = 32 << 20 // bytes of one classic table with its trailer
	maxNumber   = 1 << 23  // of an object
	maxWidth    = 8        // bytes of one field of a cross-reference stream
	maxType     = 4        // and of the field that says the kind
	rowSize     = 20       // bytes of one row of a classic table
)

type entryKind byte

const (
	free entryKind = iota
	inUse
	compressed // inside an object stream
)

// entry is where an object is: its offset and generation, or the object stream
// it is in and its index there.
type entry struct {
	kind     entryKind
	off, gen int64
}

// generation is always 0 for an object in an object stream.
func (e entry) generation() int64 {
	if e.kind == inUse {
		return e.gen
	}
	return 0
}

// area is a part of the file that is one thing.
type area struct{ from, to int64 }

// xref is what the cross-reference sections say, the newest first.
type xref struct {
	entries  map[int64]entry
	trailers []dict
	total    int             // entries read, over all sections
	streams  map[int64]bool  // the offsets of the sections that are objects
	areas    []area          // of the sections
	lengths  map[int64]int64 // the numbers that are objects in object streams
}

// tail is the one form of the file's end that every reader takes. Without it
// some repair the file, or start from an earlier startxref.
var tail = regexp.MustCompile(`^[\n\r]startxref[\n\r ]+(\d{1,18})[\x00\t\n\f\r ]+%%EOF`)

// readXref follows startxref and every /Prev.
func (f *file) readXref() (*xref, error) {
	n := min(f.size, 1024)
	end, err := f.bytes(f.size-n, n)
	if err != nil {
		return nil, err
	}
	last := max(0, bytes.LastIndex(end, []byte("startxref"))-1)
	m := tail.FindSubmatchIndex(end[last:])
	if m == nil {
		return nil, errDoubt
	}
	from := f.size - n + int64(last)
	// The numbers after each startxref, by where they stand.
	starts := map[int64]token{}
	starts[from+int64(m[2])] = token{kind: tWord, at: from + int64(m[2]), end: from + int64(m[3]), text: string(end[last+m[2] : last+m[3]])}
	off, ok := number(string(end[last+m[2] : last+m[3]]))
	if !ok || !f.startsAt(off) {
		return nil, errDoubt
	}
	x := &xref{entries: map[int64]entry{}, streams: map[int64]bool{}}
	seen := map[int64]bool{}
	held := 0 // tokens of the trailers
	for {
		if !ok || seen[off] || len(seen) == maxSections {
			return nil, errDoubt
		}
		seen[off] = true
		trailer, end, err := f.section(x, off)
		if err != nil {
			return nil, err
		}
		if err := f.spend(end - off); err != nil {
			return nil, err
		}
		for _, v := range trailer {
			held += 1 + len(v)
		}
		if size, ok := trailer["Size"].number(); !ok || size > maxNumber || held > maxTokens {
			return nil, errDoubt
		}
		for _, key := range []string{"Encrypt", "XRefStm"} {
			if _, has := trailer[key]; has {
				return nil, errDoubt
			}
		}
		if err := f.maskID(trailer); err != nil {
			return nil, err
		}
		x.trailers = append(x.trailers, trailer)
		x.areas = append(x.areas, area{off, end})
		if l, err := f.lexer(end, 256); err == nil {
			if t := l.next(); t.kind == tWord && t.text == "startxref" {
				t = l.next()
				starts[t.at] = t
			}
		}
		prev, has := trailer["Prev"]
		if !has {
			break
		}
		if off, ok = prev.number(); ok {
			f.point(prev[0], off)
		}
	}
	for _, t := range starts {
		if off, ok := (value{t}).number(); ok {
			f.point(t, off)
			x.areas = append(x.areas, area{t.at, t.end})
		}
	}
	return x, nil
}

// startsAt says whether every reader starts from the section at off, where the
// last startxref leads. In a linearized file that is still as long as it was
// written, some start from the section after the first object.
func (f *file) startsAt(off int64) bool {
	l, err := f.lexer(0, maxObject)
	if err != nil {
		return false
	}
	for range 3 { // num gen obj
		l.next()
	}
	v, err := l.value()
	if err != nil {
		return false
	}
	if v[0].kind != tDictOpen {
		return true
	}
	d, err := v.dict()
	if err != nil {
		return false
	}
	if _, linearized := d["Linearized"]; !linearized {
		return true
	}
	if n, ok := d["L"].number(); ok && n != f.size {
		return true
	}
	head, err := f.bytes(0, min(f.size, 1024))
	if err != nil {
		return false
	}
	end := int64(bytes.Index(head, []byte("endobj")))
	if end < 0 || l.next().at != end {
		return false
	}
	end += int64(len("endobj"))
	between, err := f.bytes(end, off-end)
	return err == nil && len(bytes.Trim(between, whiteSpace)) == 0
}

// point has a number hashed as the place it leads to.
func (f *file) point(t token, off int64) {
	f.spans = append(f.spans, span{kind: pointer, off: t.at, len: t.end - t.at, to: []int64{off}})
}

// section reads the section at off, and says where it ends.
func (f *file) section(x *xref, off int64) (trailer dict, end int64, err error) {
	l, err := f.lexer(off, maxTable)
	if err != nil {
		return nil, 0, err
	}
	first := l.next()
	if first.at != off || first.kind != tWord {
		return nil, 0, errDoubt
	}
	here := map[int64]bool{} // the numbers this section has spoken of
	add := func(num int64, e entry) error {
		if here[num] || num > maxNumber || x.total == maxEntries {
			return errDoubt
		}
		here[num] = true
		x.total++
		if _, newer := x.entries[num]; !newer {
			x.entries[num] = e
		}
		return nil
	}
	if first.text == "xref" {
		return f.table(l, add)
	}
	return f.streamSection(x, off, add)
}

func (f *file) table(l *lexer, add func(int64, entry) error) (dict, int64, error) {
	num := func() (int64, bool) { return value{l.next()}.number() }
	from := l.pos
	var offs []token
	var to []int64
	row := from - rowSize // where the last one read starts
	for {
		t := l.next()
		if t.at < row+rowSize {
			return nil, 0, errDoubt
		}
		if t.kind == tWord && t.text == "trailer" {
			body, err := f.bytes(from, t.at-from)
			// Some readers repair a table that holds one of these.
			if err != nil || bytes.ContainsAny(body, "%\x00") {
				return nil, 0, errDoubt
			}
			for _, o := range offs {
				clear(body[o.at-from : o.end-from])
			}
			f.spans = append(f.spans, span{kind: pointer, off: from, len: t.at - from, same: body, to: to})
			return l.dict()
		}
		start, ok := value{t}.number()
		count, ok2 := num()
		if !ok || !ok2 || count > maxEntries {
			return nil, 0, errDoubt
		}
		for i := range count {
			at, second, state := l.next(), l.next(), l.next()
			off, ok := value{at}.number()
			gen, ok2 := value{second}.number()
			if !ok || !ok2 || state.text != "n" && state.text != "f" {
				return nil, 0, errDoubt
			}
			// Some readers go by the bytes and not by the words.
			if i > 0 && at.at != row+rowSize || second.at != at.at+11 || state.at != at.at+17 {
				return nil, 0, errDoubt
			}
			row = at.at
			e := entry{}
			if state.text == "n" {
				e = entry{kind: inUse, off: off, gen: gen}
				offs, to = append(offs, at), append(to, off)
			}
			if err := add(start+i, e); err != nil {
				return nil, 0, err
			}
		}
	}
}

// header reads "num gen obj" at off and returns the lexer just after it.
func (f *file) header(off int64) (l *lexer, num, gen int64, err error) {
	if l, err = f.lexer(off, maxObject); err != nil {
		return nil, 0, 0, err
	}
	a, b, c := l.next(), l.next(), l.next()
	num, ok := value{a}.number()
	gen, ok2 := value{b}.number()
	if !ok || !ok2 || a.at != off || c.kind != tWord || c.text != "obj" {
		return nil, 0, 0, errDoubt
	}
	return l, num, gen, nil
}

// numbers reads an array of whole numbers.
func numbers(v value) ([]int64, bool) {
	if len(v) < 2 || v[0].kind != tArrayOpen || v[len(v)-1].kind != tArrayClose {
		return nil, false
	}
	out := make([]int64, 0, len(v)-2)
	for _, t := range v[1 : len(v)-1] {
		n, ok := value{t}.number()
		if !ok {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func (f *file) streamSection(x *xref, off int64, add func(int64, entry) error) (dict, int64, error) {
	l, num, _, err := f.header(off)
	if err != nil {
		return nil, 0, err
	}
	// Some readers repair a file whose table is object 0.
	if num == 0 {
		return nil, 0, errDoubt
	}
	d, _, err := l.dict()
	if err != nil || d["Type"].name() != "XRef" {
		return nil, 0, errDoubt
	}
	w, ok := numbers(d["W"])
	if !ok || len(w) != 3 || w[0] > maxType || w[1] > maxWidth || w[2] > maxWidth || w[1] == 0 {
		return nil, 0, errDoubt
	}
	size, ok := d["Size"].number()
	index := []int64{0, size}
	if v, has := d["Index"]; has {
		index, ok = numbers(v)
	}
	if !ok || len(index)%2 != 0 {
		return nil, 0, errDoubt
	}
	rows := int64(0)
	for i := 1; i < len(index); i += 2 {
		if index[i] > int64(maxEntries-x.total)-rows {
			return nil, 0, errDoubt
		}
		rows += index[i]
	}
	n, ok := d["Length"].number()
	if !ok || n > maxTable {
		return nil, 0, errDoubt
	}
	start, end, err := f.stream(l.next(), l, n)
	if err != nil {
		return nil, 0, err
	}
	data, err := f.bytes(start, n)
	if err != nil {
		return nil, 0, err
	}
	data, rest, err := decode(d, data, int(w[0]+w[1]+w[2]), int(rows))
	if err != nil {
		return nil, 0, err
	}
	at := int64(0)
	field := func(n int64) (int64, []byte) {
		b := data[at:][:n]
		at += n
		var v uint64
		for _, c := range b {
			v = v<<8 | uint64(c)
		}
		return int64(v), b //nolint:gosec // one that is too large is refused as negative
	}
	var to []int64
	for i := 0; i < len(index); i += 2 {
		for j := range index[i+1] {
			t := int64(1) // the type when the first field has no bytes
			if w[0] > 0 {
				t, _ = field(w[0])
			}
			second, b := field(w[1])
			third, _ := field(w[2])
			var e entry
			switch t {
			case 0:
			case 1:
				e = entry{kind: inUse, off: second, gen: third}
				to = append(to, second)
				clear(b)
			case 2:
				e = entry{kind: compressed, off: second, gen: third}
			default:
				return nil, 0, errDoubt
			}
			if err := add(index[i]+j, e); err != nil {
				return nil, 0, err
			}
		}
	}
	x.streams[off] = true
	f.spans = append(f.spans, span{kind: pointer, off: start, len: n, same: append(data, rest...), to: to})
	f.maskLength(d)
	return d, end, nil
}

// decode undoes the stream's filter and predictor: exactly rows of width bytes.
// rest is what follows the compressed data.
func decode(d dict, data []byte, width, rows int) (out, rest []byte, err error) {
	filter, filtered := d["Filter"]
	parms, predicted := d["DecodeParms"]
	if predicted {
		if !filtered {
			return nil, nil, errDoubt
		}
		if predicted, err = predictor(unwrap(parms), width); err != nil {
			return nil, nil, err
		}
	}
	line := width
	if predicted {
		line++ // each row starts with the filter it was written with
	}
	if out, rest, err = unpack(filter, data, int64(line*rows)); err != nil || len(out) != line*rows {
		return nil, nil, errDoubt
	}
	if predicted {
		out, err = unpredict(out, width, rows)
	}
	return out, rest, err
}

// unpack undoes a stream's Flate filter, or none. rest is what follows the
// compressed data.
func unpack(filter value, data []byte, limit int64) (out, rest []byte, err error) {
	if filter == nil {
		return data, nil, nil
	}
	if unwrap(filter).name() != "FlateDecode" {
		return nil, nil, errDoubt
	}
	r := bytes.NewReader(data)
	z, err := zlib.NewReader(r)
	if err != nil {
		return nil, nil, errDoubt
	}
	out, err = io.ReadAll(io.LimitReader(z, limit+1))
	if err != nil || int64(len(out)) > limit {
		return nil, nil, errDoubt
	}
	return out, data[len(data)-r.Len():], nil
}

// unwrap takes the one item out of an array.
func unwrap(v value) value {
	if len(v) > 2 && v[0].kind == tArrayOpen {
		return v[1 : len(v)-1]
	}
	return v
}

// predictor reads the parameters and says whether PNG predictors were used.
func predictor(v value, width int) (bool, error) {
	if len(v) < 2 || v[0].kind != tDictOpen || len(v)%2 != 0 {
		return false, errDoubt
	}
	p := map[string]int64{"Predictor": 1, "Columns": 1, "Colors": 1, "BitsPerComponent": 8}
	for i := 1; i < len(v)-1; i += 2 {
		n, ok := value{v[i+1]}.number()
		if _, known := p[v[i].text]; v[i].kind != tName || !known || !ok {
			return false, errDoubt
		}
		p[v[i].text] = n
	}
	if p["Predictor"] == 1 {
		return false, nil
	}
	if p["Predictor"] < 10 || p["Predictor"] > 15 || p["Columns"] != int64(width) || p["Colors"] != 1 || p["BitsPerComponent"] != 8 {
		return false, errDoubt
	}
	return true, nil
}

// unpredict undoes the PNG filters, one byte to a pixel.
func unpredict(in []byte, width, rows int) ([]byte, error) {
	out := make([]byte, width*rows)
	above := make([]byte, width)
	for r := range rows {
		line := in[r*(width+1):][:width+1]
		row := out[r*width:][:width]
		for i := range row {
			var left, corner byte
			if i > 0 {
				left, corner = row[i-1], above[i-1]
			}
			up := above[i]
			var guess byte
			switch line[0] {
			case 0:
			case 1:
				guess = left
			case 2:
				guess = up
			case 3:
				guess = byte((int(left) + int(up)) / 2)
			case 4:
				guess = paeth(left, up, corner)
			default:
				return nil, errDoubt
			}
			row[i] = line[i+1] + guess
		}
		above = row
	}
	return out, nil
}

func paeth(left, up, corner byte) byte {
	p := int(left) + int(up) - int(corner)
	a, b, c := abs(p-int(left)), abs(p-int(up)), abs(p-int(corner))
	switch {
	case a <= b && a <= c:
		return left
	case b <= c:
		return up
	}
	return corner
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
