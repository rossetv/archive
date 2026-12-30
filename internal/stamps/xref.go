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
	maxWidth    = 8        // bytes of one field of a cross-reference stream
)

type entryKind byte

const (
	free entryKind = iota
	inUse
	compressed // inside an object stream
)

type entry struct {
	kind     entryKind
	off, gen int64
}

// xref is what the cross-reference sections say, the newest first.
type xref struct {
	entries  map[int64]entry
	trailers []dict
	total    int // entries read, over all sections
}

var tail = regexp.MustCompile(`startxref[\x00\t\n\f\r ]+(\d{1,18})[\x00\t\n\f\r ]+%%EOF[\x00\t\n\f\r ]*$`)

// readXref follows startxref and every /Prev.
func (f *file) readXref() (*xref, error) {
	n := min(f.size, 1024)
	end, err := f.bytes(f.size-n, n)
	if err != nil {
		return nil, err
	}
	m := tail.FindSubmatch(end)
	if m == nil {
		return nil, errDoubt
	}
	off, ok := number(string(m[1]))
	x := &xref{entries: map[int64]entry{}}
	seen := map[int64]bool{}
	for {
		if !ok || seen[off] || len(seen) == maxSections {
			return nil, errDoubt
		}
		seen[off] = true
		trailer, err := f.section(x, off)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"Encrypt", "XRefStm"} {
			if _, has := trailer[key]; has {
				return nil, errDoubt
			}
		}
		x.trailers = append(x.trailers, trailer)
		prev, has := trailer["Prev"]
		if !has {
			return x, nil
		}
		off, ok = prev.number()
	}
}

func (f *file) section(x *xref, off int64) (dict, error) {
	l, err := f.lexer(off, maxTable)
	if err != nil {
		return nil, err
	}
	first := l.next()
	if first.at != off || first.kind != tWord {
		return nil, errDoubt
	}
	here := map[int64]bool{} // the numbers this section has spoken of
	add := func(num int64, e entry) error {
		if here[num] || x.total == maxEntries {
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
		return table(l, add)
	}
	return f.streamSection(x, off, add)
}

func table(l *lexer, add func(int64, entry) error) (dict, error) {
	num := func() (int64, bool) { return value{l.next()}.number() }
	for {
		t := l.next()
		if t.kind == tWord && t.text == "trailer" {
			return l.dict()
		}
		start, ok := value{t}.number()
		count, ok2 := num()
		if !ok || !ok2 || count > maxEntries {
			return nil, errDoubt
		}
		for i := range count {
			off, ok := num()
			gen, ok2 := num()
			state := l.next()
			if !ok || !ok2 || state.text != "n" && state.text != "f" {
				return nil, errDoubt
			}
			e := entry{kind: inUse, off: off, gen: gen}
			if state.text == "f" {
				e = entry{}
			}
			if err := add(start+i, e); err != nil {
				return nil, err
			}
		}
	}
}

// header reads "num gen obj" at off and returns the lexer just after it.
func (f *file) header(off int64) (l *lexer, num, gen int64, err error) {
	if l, err = f.lexer(off, maxDict); err != nil {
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

// object reads the dictionary of the object that the table puts at an offset,
// which must carry the number and generation asked for.
func (f *file) object(x *xref, num, gen int64) (dict, *lexer, error) {
	e := x.entries[num]
	if e.kind != inUse || e.gen != gen {
		return nil, nil, errDoubt
	}
	l, n, g, err := f.header(e.off)
	if err != nil || n != num || g != gen {
		return nil, nil, errDoubt
	}
	d, err := l.dict()
	return d, l, err
}

// stream reads the bytes of the stream whose dictionary l has just read, and
// says where in the file they start. The length must be a direct number.
func (f *file) stream(d dict, l *lexer, limit int64) ([]byte, int64, error) {
	if t := l.next(); t.kind != tWord || t.text != "stream" {
		return nil, 0, errDoubt
	}
	c, _ := l.byte()
	if c == '\r' {
		c, _ = l.byte()
	}
	n, ok := d["Length"].number()
	if c != '\n' || !ok || n > limit {
		return nil, 0, errDoubt
	}
	start := l.pos
	data, err := f.bytes(start, n)
	if err != nil {
		return nil, 0, err
	}
	after, err := f.lexer(start+n, 64)
	if err != nil {
		return nil, 0, err
	}
	if t := after.next(); t.kind != tWord || t.text != "endstream" {
		return nil, 0, errDoubt
	}
	return data, start, nil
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

func (f *file) streamSection(x *xref, off int64, add func(int64, entry) error) (dict, error) {
	l, _, _, err := f.header(off)
	if err != nil {
		return nil, err
	}
	d, err := l.dict()
	if err != nil || d["Type"].name() != "XRef" {
		return nil, errDoubt
	}
	w, ok := numbers(d["W"])
	if !ok || len(w) != 3 || w[0] > maxWidth || w[1] > maxWidth || w[2] > maxWidth || w[1] == 0 {
		return nil, errDoubt
	}
	width := int(w[0] + w[1] + w[2])
	size, ok := d["Size"].number()
	index := []int64{0, size}
	if v, has := d["Index"]; has {
		index, ok = numbers(v)
	}
	if !ok || len(index)%2 != 0 {
		return nil, errDoubt
	}
	rows := 0
	for i := 1; i < len(index); i += 2 {
		if index[i] > int64(maxEntries-x.total-rows) {
			return nil, errDoubt
		}
		rows += int(index[i])
	}
	data, _, err := f.stream(d, l, maxTable)
	if err != nil {
		return nil, err
	}
	if data, err = decode(d, data, width, rows); err != nil {
		return nil, err
	}
	field := func(n int64) int64 {
		var v uint64
		for _, c := range data[:n] {
			v = v<<8 | uint64(c)
		}
		data = data[n:]
		return int64(v)
	}
	for i := 0; i < len(index); i += 2 {
		for j := range index[i+1] {
			t := int64(1) // the type when the first field has no bytes
			if w[0] > 0 {
				t = field(w[0])
			}
			second, third := field(w[1]), field(w[2])
			var e entry
			switch t {
			case 0:
			case 1:
				e = entry{kind: inUse, off: second, gen: third}
			case 2:
				e = entry{kind: compressed}
			default:
				return nil, errDoubt
			}
			if err := add(index[i]+j, e); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

// decode undoes the stream's filter and predictor: exactly rows of width bytes.
func decode(d dict, data []byte, width, rows int) ([]byte, error) {
	filter, filtered := d["Filter"]
	parms, hasParms := d["DecodeParms"]
	if !filtered {
		if hasParms || len(data) != width*rows {
			return nil, errDoubt
		}
		return data, nil
	}
	if unwrap(filter).name() != "FlateDecode" {
		return nil, errDoubt
	}
	predicted := false
	if hasParms {
		var err error
		if predicted, err = predictor(unwrap(parms), width); err != nil {
			return nil, err
		}
	}
	line := width
	if predicted {
		line++ // each row starts with the filter it was written with
	}
	z, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, errDoubt
	}
	out, err := io.ReadAll(io.LimitReader(z, int64(line*rows)+1))
	if err != nil || len(out) != line*rows {
		return nil, errDoubt
	}
	if !predicted {
		return out, nil
	}
	return unpredict(out, width, rows)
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
