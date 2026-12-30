package stamps

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
)

const maxUnpacked = 32 << 20 // bytes all object streams together unpack to

// refused are the names that give no hash. A signed file must stay as it is,
// and a script may print the file's own dates on a page.
var refused = map[string]bool{"ByteRange": true, "JavaScript": true, "JS": true, "XFA": true, "OnInstantiate": true}

// object is one that stands in the file itself.
type object struct {
	value       value
	dict        dict  // of a stream
	start, size int64 // of the stream's data
	end         int64 // after endobj
	broken      bool  // no reader can be relied on to make anything of it
}

// objects is what reading every live object once gathers.
type objects struct {
	*file
	x        *xref
	root     int64
	info     int64           // 0 for none
	dates    dict            // the Info dictionary
	datesIn  *file           // and where it stands
	strings  map[int64]spot  // the short strings that are objects of their own
	refs     map[int64]int   // how often each number is referred to
	numbers  map[int64]int64 // the packed objects that are a number, which may be a length
	metadata value
	held     []pack // the object streams read
	unpacked int64
	items    int64 // in the object streams, those no longer in use too
	missing  bool  // something refers to an object that is not there
	unread   bool  // an object stream holds more than was read
}

// spot is where a string stands, in the file or in what an object stream holds.
type spot struct {
	in      *file
	at, end int64
}

// pack is an object stream, what it holds and the bytes after that.
type pack struct {
	object
	in   *file
	rest []byte
}

// readObjects reads every live object and adds the spans in them.
func (f *file) readObjects(x *xref) error {
	o := &objects{file: f, x: x, strings: map[int64]spot{}, refs: map[int64]int{}, numbers: map[int64]int64{}}
	newest := x.trailers[0]
	root, _, ok := newest["Root"].ref()
	if !ok {
		return errDoubt
	}
	o.root = root
	if info, gen, ok := newest["Info"].ref(); ok && gen == x.entries[info].generation() {
		o.info = info
	}
	for _, trailer := range x.trailers {
		for key, v := range trailer {
			if key == "Info" {
				if num, gen, ok := v.ref(); ok {
					o.follow(num, gen)
				}
				continue
			}
			if err := o.scan(v); err != nil {
				return err
			}
		}
	}
	x.lengths = o.numbers
	var hidden []int64
	if o.info != 0 {
		hidden = append(hidden, o.info)
	}
	packs := map[int64]map[int64]int64{} // by object stream, the index of each live object
	for num, e := range x.entries {
		if e.kind == compressed {
			if packs[e.off] == nil {
				packs[e.off] = map[int64]int64{}
			}
			packs[e.off][num] = e.gen
		}
	}
	for num, live := range packs {
		if err := o.pack(num, live); err != nil {
			return err
		}
		hidden = append(hidden, num)
	}
	areas := x.areas
	read := len(x.streams) // objects that stand in the file itself
	for num, e := range x.entries {
		if e.kind != inUse {
			continue
		}
		// Some programs write 0 for an object that is not there.
		if e.off == 0 || x.streams[e.off] {
			hidden = append(hidden, num)
			continue
		}
		at, err := f.object(x, num, e.gen)
		if err != nil {
			return err
		}
		if at.broken {
			hidden = append(hidden, num)
		}
		read++
		// Only an object stream has this key, and this one is in no use.
		if _, is := at.dict["First"]; is && packs[num] == nil {
			o.unread = true
		}
		areas = append(areas, area{e.off, at.end})
		if err := o.visit(f, num, at.value); err != nil {
			return err
		}
	}
	// Were an object inside another, a stamp in it could show as the other's.
	slices.SortFunc(areas, func(a, b area) int { return cmp.Compare(a.from, b.from) })
	for i := 1; i < len(areas); i++ {
		if areas[i].from < areas[i-1].to {
			return errDoubt
		}
	}
	// An object that is not there is null, but some readers then search the file
	// and take whatever they find, of any number.
	if o.missing {
		if n, err := f.headers(); err != nil || o.unread || n != read {
			return errDoubt
		}
	}
	// Were one of these referred to, what is left out might show, or a reader
	// might look for the object that is not there or is broken.
	for _, num := range hidden {
		if o.refs[num] > 0 {
			return errDoubt
		}
	}
	if err := o.maskInfo(); err != nil {
		return err
	}
	for _, p := range o.held {
		if err := f.replace(p.object, p.in, p.rest); err != nil {
			return err
		}
	}
	if num, gen, ok := o.metadata.ref(); ok && o.refs[num] == 1 && x.entries[num].kind == inUse {
		return f.maskXMP(x, num, gen)
	}
	return nil
}

// visit reads what one live object says. in is where it stands.
func (o *objects) visit(in *file, num int64, v value) error {
	if err := o.scan(v); err != nil {
		return err
	}
	if len(v) == 1 && v[0].kind == tString && v[0].end-v[0].at-2 <= maxDate {
		o.strings[num] = spot{in, v[0].at, v[0].end}
	}
	if num != o.root && num != o.info {
		return nil
	}
	d, err := v.dict()
	if err != nil {
		return err
	}
	if num == o.root {
		o.metadata = d["Metadata"]
	}
	if num == o.info {
		o.dates, o.datesIn = d, in
	}
	return nil
}

// follow notes where a reference leads to no object: none has that number, or
// the one that does is of another generation.
func (o *objects) follow(num, gen int64) {
	e := o.x.entries[num]
	if e.kind == free || e.kind == inUse && e.off == 0 || gen != e.generation() {
		o.missing = true
	}
}

// scan counts the references in a value and looks for the refused names.
func (o *objects) scan(v value) error {
	for i, t := range v {
		switch t.kind {
		case tName:
			if name, ok := unescape(t.text); !ok || refused[name] {
				return errDoubt
			}
		case tWord:
			switch t.text {
			case "true", "false", "null":
			case "R":
				if i < 2 {
					return errDoubt
				}
				num, gen, ok := v[i-2 : i+1].ref()
				if !ok {
					return errDoubt
				}
				o.follow(num, gen)
				// Others are not there to be shown, and could be without end.
				if o.x.entries[num].kind != free {
					o.refs[num]++
				}
			default:
				if strings.Trim(t.text, "+-.0123456789") != "" {
					return errDoubt
				}
			}
		}
	}
	return nil
}

// pack reads an object stream, of which live are the objects still in use.
func (o *objects) pack(num int64, live map[int64]int64) error {
	at, err := o.object(o.x, num, 0)
	if err != nil {
		return err
	}
	_, extends := at.dict["Extends"]
	_, predicted := at.dict["DecodeParms"]
	count, ok := at.dict["N"].number()
	first, ok2 := at.dict["First"].number()
	if at.dict["Type"].name() != "ObjStm" || extends || predicted || !ok || !ok2 || at.size > maxUnpacked {
		return errDoubt
	}
	if o.items += count; o.items > maxEntries {
		return errDoubt
	}
	data, err := o.bytes(at.start, at.size)
	if err != nil {
		return err
	}
	data, rest, err := unpack(at.dict["Filter"], data, maxUnpacked)
	if err != nil {
		return err
	}
	if o.unpacked += int64(len(data)); o.unpacked > maxUnpacked || first > int64(len(data)) {
		return errDoubt
	}
	in := &file{r: bytes.NewReader(data), size: int64(len(data))}
	type item struct{ num, off int64 }
	var items []item
	head, err := in.lexer(0, first)
	if err != nil {
		return err
	}
	for range count {
		num, ok := value{head.next()}.number()
		off, ok2 := value{head.next()}.number()
		if !ok || !ok2 {
			return errDoubt
		}
		items = append(items, item{num, first + off})
	}
	for num, index := range live {
		if index < 0 || index >= count || items[index].num != num {
			return errDoubt
		}
	}
	for i, it := range items {
		end := in.size
		if i+1 < len(items) {
			end = items[i+1].off
		}
		if it.off >= end || end > in.size {
			return errDoubt
		}
		l, err := in.lexer(it.off, end-it.off)
		if err != nil {
			return err
		}
		v, err := l.value()
		if err != nil {
			return err
		}
		if _, is := live[it.num]; !is {
			o.unread = true
			continue
		}
		if n, ok := v.number(); ok {
			o.numbers[it.num] = n
		}
		if err := o.visit(in, it.num, v); err != nil {
			return err
		}
	}
	o.held = append(o.held, pack{at, in, rest})
	return nil
}

// object reads the object that the table puts at an offset, which must carry
// the number and generation asked for.
func (f *file) object(x *xref, num, gen int64) (object, error) {
	e := x.entries[num]
	if e.kind != inUse || e.gen != gen {
		return object{}, errDoubt
	}
	l, n, g, err := f.header(e.off)
	if err != nil || n != num || g != gen {
		return object{}, errDoubt
	}
	o := object{}
	if o.value, err = l.value(); err != nil {
		return object{}, err
	}
	t := l.next()
	if t.kind == tWord && t.text == "endobj" {
		o.end = t.end
		return o, f.spend(o.end - e.off)
	}
	if o.value[0].kind == tName {
		// One generator leaves out the brackets of a dictionary, and the end of its stream.
		for t.kind == tName || t.kind == tWord && t.text != "stream" {
			if _, ok := (value{t}).number(); t.kind == tWord && !ok || len(o.value) == maxTokens {
				return object{}, errDoubt
			}
			o.value = append(o.value, t)
			t = l.next()
		}
		if t.kind != tWord {
			return object{}, errDoubt
		}
		o.end, o.broken = t.end, true
		return o, f.spend(o.end - e.off)
	}
	if o.dict, err = o.value.dict(); err != nil {
		return object{}, err
	}
	if o.size, err = f.length(x, o.dict["Length"]); err != nil {
		return object{}, err
	}
	if o.start, o.end, err = f.stream(t, l, o.size); err != nil {
		return object{}, err
	}
	return o, f.spend(o.end - e.off)
}

// length reads a stream's length, which may be an object of its own.
func (f *file) length(x *xref, v value) (int64, error) {
	if n, ok := v.number(); ok {
		return n, nil
	}
	num, gen, ok := v.ref()
	if !ok {
		return 0, errDoubt
	}
	if n, ok := x.lengths[num]; ok && gen == 0 {
		return n, nil
	}
	e := x.entries[num]
	if e.kind != inUse || e.gen != gen {
		return 0, errDoubt
	}
	l, _, _, err := f.header(e.off) // its number is checked with the other objects
	if err != nil {
		return 0, err
	}
	size, ok := value{l.next()}.number()
	if t := l.next(); !ok || t.kind != tWord || t.text != "endobj" {
		return 0, errDoubt
	}
	return size, f.spend(l.pos - e.off)
}

// stream checks that a stream's data is as long as it says, with word the token
// after the dictionary, and says where the data starts and the object ends.
func (f *file) stream(word token, l *lexer, size int64) (start, end int64, err error) {
	if word.kind != tWord || word.text != "stream" {
		return 0, 0, errDoubt
	}
	c, _ := l.byte()
	if c == '\r' {
		c, _ = l.byte()
	}
	if c != '\n' || size > f.size-l.pos {
		return 0, 0, errDoubt
	}
	start = l.pos
	after, err := f.lexer(start+size, 256)
	if err != nil {
		return 0, 0, err
	}
	a, b := after.next(), after.next()
	if a.text != "endstream" || a.kind != tWord || b.text != "endobj" || b.kind != tWord {
		return 0, 0, errDoubt
	}
	// A comment here would be data to a reader that looks for the end itself.
	between, err := f.bytes(start+size, a.at-start-size)
	if err != nil || len(bytes.Trim(between, whiteSpace)) > 0 {
		return 0, 0, errDoubt
	}
	return start, b.end, nil
}
