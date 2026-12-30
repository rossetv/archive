package stamps

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// doc is what differs between the sample documents. The object numbers are
// fixed: 1 catalog, 2 pages, 3 page, 4 content, 5 metadata, 6 info, 7 link,
// 8 note, 9 picture, 10 attachment, 11 form field.
type doc struct {
	created, modified, id1, id2 string // as written, delimiters included
	xmpDate, xmpID, title       string
	text, link, note, noteDate  string
	picture, attachment, field  string
	meta                        string // what says the metadata is readable XML
	info, catalog, trailer      string // extra entries
}

func sample() doc {
	return doc{
		created: "(D:20240102030405+01'00')", modified: "(D:20240102030405Z)",
		id1: "<0123456789ABCDEF0123456789ABCDEF>", id2: "<FEDCBA9876543210FEDCBA9876543210>",
		xmpDate: "2024-01-02T03:04:05+01:00", xmpID: "uuid:11111111-2222-3333-4444-555555555555",
		title: "Water bill", text: "Due on 1 March", link: "https://example.com/pay",
		note: "Paid", noteDate: "D:20240101", picture: "\x01\x02\x03", attachment: "a,b\n1,2", field: "Alex",
		meta: "/Subtype /XML",
	}
}

// stamped is sample as downloaded again: every stamp new, nothing else.
func stamped() doc {
	d := sample()
	d.created, d.modified = "(D:20250607080910+02'00')", "(D:20250607080910Z)"
	d.id1, d.id2 = "<11111111111111111111111111111111>", "<22222222222222222222222222222222>"
	d.xmpDate, d.xmpID = "2025-06-07T08:09:10+02:00", "uuid:99999999-8888-7777-6666-555555555555"
	return d
}

func stream(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

func (d doc) xmp() string {
	return `<?xpacket begin="" id="x"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF><!-- made up -->` +
		`<rdf:Description rdf:about="" xmp:CreateDate="` + d.xmpDate + `" xmp:MetadataDate='` + d.xmpDate + `' xmpMM:DocumentID="` + d.xmpID + `">` +
		`<xmp:ModifyDate>` + d.xmpDate + `</xmp:ModifyDate><xmpMM:InstanceID>` + d.xmpID + `</xmpMM:InstanceID>` +
		`<dc:title>` + d.title + `</dc:title></rdf:Description></rdf:RDF></x:xmpmeta><?xpacket end="w"?>`
}

func (d doc) objects() []string {
	return []string{
		"<< /Type /Catalog /Pages 2 0 R /Metadata 5 0 R " + d.catalog + " >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Annots [7 0 R 8 0 R 11 0 R] >>",
		stream("", "BT ("+d.text+") Tj ET"),
		stream("/Type /Metadata "+d.meta, d.xmp()),
		"<< /Producer (Made up \\(1) /CreationDate " + d.created + " /ModDate " + d.modified + " " + d.info + " >>",
		"<< /Type /Annot /Subtype /Link /A << /S /URI /URI (" + d.link + ") >> >>",
		"<< /Type /Annot /Subtype /Text /Contents (" + d.note + ") /M (" + d.noteDate + ") >>",
		stream("/Type /XObject /Subtype /Image", d.picture),
		stream("/Type /EmbeddedFile", d.attachment),
		"<< /Type /Annot /Subtype /Widget /FT /Tx /V (" + d.field + ") >>",
	}
}

func (d doc) trailerEntries(size int) string {
	return fmt.Sprintf("/Size %d /Root 1 0 R /Info 6 0 R /ID [%s %s] %s", size, d.id1, d.id2, d.trailer)
}

// classic writes the document with one table.
func classic(d doc) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	var offs []int
	for i, o := range d.objects() {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< %s >>\nstartxref\n%d\n%%%%EOF\n", d.trailerEntries(len(offs)+1), at)
	return b.Bytes()
}

// update appends a new revision of the Info dictionary, as an incremental
// save does. prev nil means the table file already points to.
func update(file []byte, d doc, prev ...int) []byte {
	old := startxref(file)
	if len(prev) > 0 {
		old = prev[0]
	}
	b := bytes.NewBuffer(slices.Clone(file))
	obj := b.Len()
	fmt.Fprintf(b, "6 0 obj\n%s\nendobj\n", d.objects()[5])
	at := b.Len()
	fmt.Fprintf(b, "xref\n0 1\n0000000000 65535 f \n6 1\n%010d 00000 n \ntrailer\n<< %s /Prev %d >>\nstartxref\n%d\n%%%%EOF\n",
		obj, d.trailerEntries(12), old, at)
	return b.Bytes()
}

func startxref(file []byte) int {
	var n int
	fmt.Sscan(string(file[bytes.LastIndex(file, []byte("startxref"))+10:]), &n)
	return n
}

// streamed writes the document with a cross-reference stream. A filter below
// zero leaves out the predictor, another one is used for every row, and 5
// takes the five in turn.
func streamed(d doc, filter int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	rows := [][]byte{{0, 0, 0, 0, 0}}
	row := func(kind byte, off int) {
		rows = append(rows, []byte{kind, byte(off >> 16), byte(off >> 8), byte(off), 0})
	}
	for i, o := range d.objects() {
		row(1, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	row(1, at)
	var plain []byte
	above := make([]byte, 5)
	for i, r := range rows {
		if filter < 0 {
			plain = append(plain, r...)
			continue
		}
		f := filter
		if f == 5 {
			f = i % 5
		}
		plain = append(plain, byte(f))
		for j, c := range r {
			var left, corner byte
			if j > 0 {
				left, corner = r[j-1], above[j-1]
			}
			guess := []byte{0, left, above[j], byte((int(left) + int(above[j])) / 2), paeth(left, above[j], corner)}[f]
			plain = append(plain, c-guess)
		}
		above = r
	}
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write(plain)
	w.Close()
	parms := ""
	if filter >= 0 {
		parms = "/DecodeParms << /Predictor 12 /Columns 5 >>"
	}
	dict := fmt.Sprintf("/Type /XRef /W [1 3 1] /Index [0 %d] /Filter /FlateDecode %s %s", len(rows), parms, d.trailerEntries(len(rows)))
	fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF\n", len(rows)-1, stream(dict, z.String()), at)
	return b.Bytes()
}

func hashOf(t testing.TB, file []byte) string {
	t.Helper()
	h, err := Hash(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

var layouts = []struct {
	name  string
	build func(doc) []byte
}{
	{"table", classic},
	{"stream", func(d doc) []byte { return streamed(d, -1) }},
	{"predictor none", func(d doc) []byte { return streamed(d, 0) }},
	{"predictor sub", func(d doc) []byte { return streamed(d, 1) }},
	{"predictor up", func(d doc) []byte { return streamed(d, 2) }},
	{"predictor average", func(d doc) []byte { return streamed(d, 3) }},
	{"predictor paeth", func(d doc) []byte { return streamed(d, 4) }},
	{"predictor mixed", func(d doc) []byte { return streamed(d, 5) }},
}

func TestSameHashWhenOnlyStampsDiffer(t *testing.T) {
	t.Parallel()
	for _, l := range layouts {
		a, b := hashOf(t, l.build(sample())), hashOf(t, l.build(stamped()))
		if a == None || a != b {
			t.Errorf("%s: %q and %q", l.name, a, b)
		}
	}
}

// Each stamp alone must be masked, or the one above passes by another's doing.
func TestEveryStampIsMasked(t *testing.T) {
	t.Parallel()
	want := hashOf(t, classic(sample()))
	s := stamped()
	for name, change := range map[string][2]string{
		"created":            {sample().created, s.created},
		"modified":           {sample().modified, s.modified},
		"first ID":           {sample().id1, s.id1},
		"second ID":          {sample().id2, s.id2},
		"date attribute":     {`CreateDate="` + sample().xmpDate, `CreateDate="` + s.xmpDate},
		"single quoted":      {`MetadataDate='` + sample().xmpDate, `MetadataDate='` + s.xmpDate},
		"date element":       {`<xmp:ModifyDate>` + sample().xmpDate, `<xmp:ModifyDate>` + s.xmpDate},
		"document attribute": {`DocumentID="` + sample().xmpID, `DocumentID="` + s.xmpID},
		"instance element":   {`<xmpMM:InstanceID>` + sample().xmpID, `<xmpMM:InstanceID>` + s.xmpID},
	} {
		other := bytes.Replace(classic(sample()), []byte(change[0]), []byte(change[1]), 1)
		if got := hashOf(t, other); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestDifferentHashForAnyOtherDifference(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*doc){
		"text":                  func(d *doc) { d.text = "Due on 2 March" },
		"date printed on page":  func(d *doc) { d.text = "Due on 1 April" },
		"picture":               func(d *doc) { d.picture = "\x01\x02\x04" },
		"link":                  func(d *doc) { d.link = "https://example.com/pat" },
		"note":                  func(d *doc) { d.note = "Owed" },
		"date of a note":        func(d *doc) { d.noteDate = "D:20250101" },
		"attachment":            func(d *doc) { d.attachment = "a,b\n1,3" },
		"form value":            func(d *doc) { d.field = "Sam " },
		"title in the metadata": func(d *doc) { d.title = "Water Bill" },
		"date of another length": func(d *doc) {
			d.created = "(D:20240102030405)"
			d.text += strings.Repeat(" ", 7) // the rest stays where it was
		},
		"ID of another length": func(d *doc) { d.id1 = "<0123>" },
	}
	for _, l := range layouts[:2] {
		want := hashOf(t, l.build(sample()))
		for name, change := range cases {
			d := sample()
			change(&d)
			if got := hashOf(t, l.build(d)); got == None || got == want {
				t.Errorf("%s, %s: %q", l.name, name, got)
			}
		}
	}
}

// Words that only quote a stamp's name are content, not stamps.
func TestNamesInContentAreNotMasked(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*doc, string){
		"page text":   func(d *doc, n string) { d.text = "/CreationDate \\(D:2024" + n + "\\)" },
		"note":        func(d *doc, n string) { d.note = "/ID [<0" + n + "> <0" + n + ">]" },
		"title":       func(d *doc, n string) { d.title = `xmp:CreateDate="202` + n + `"` },
		"xml comment": func(d *doc, n string) { d.title = `<!-- <xmp:CreateDate>202` + n + `</xmp:CreateDate> -->` },
		"cdata":       func(d *doc, n string) { d.title = `<![CDATA[<a xmp:CreateDate="202` + n + `">]]>` },
		"other key":   func(d *doc, n string) { d.info = "/Subject (/ModDate \\(D:202" + n + "\\))" },
	} {
		a, b := sample(), sample()
		set(&a, "1")
		set(&b, "2")
		ha, hb := hashOf(t, classic(a)), hashOf(t, classic(b))
		if ha == None || ha == hb {
			t.Errorf("%s: %q and %q", name, ha, hb)
		}
	}
}

func TestIncrementalUpdate(t *testing.T) {
	t.Parallel()
	a := hashOf(t, update(classic(sample()), sample()))
	b := hashOf(t, update(classic(sample()), stamped()))
	if a == None || a != b {
		t.Errorf("only the newest stamps differ: %q and %q", a, b)
	}
	d := sample()
	d.info = "/Title (Gas)"
	e := sample()
	e.info = "/Title (Oil)"
	if x, y := hashOf(t, update(classic(sample()), d)), hashOf(t, update(classic(sample()), e)); x == None || x == y {
		t.Errorf("another Info dictionary: %q and %q", x, y)
	}
	// An earlier revision is not what a reader shows, so its dates still count.
	old := sample()
	old.created = stamped().created
	if c := hashOf(t, update(classic(old), sample())); c == None || c == a {
		t.Errorf("dates of a replaced revision: %q", c)
	}
}

// A packet that is compressed, or not said to be XML, is left as it is.
func TestOnlyReadableMetadataIsMasked(t *testing.T) {
	t.Parallel()
	for _, meta := range []string{"/Subtype /XML /Filter /FlateDecode", "/Subtype /Other"} {
		a, b := sample(), sample()
		a.meta, b.meta = meta, meta
		b.xmpDate = stamped().xmpDate
		if x, y := hashOf(t, classic(a)), hashOf(t, classic(b)); x == None || x == y {
			t.Errorf("%s: %q and %q", meta, x, y)
		}
	}
}

func TestMaskedLengthCounts(t *testing.T) {
	t.Parallel()
	sum := func(data string, n int64) string {
		f := &file{r: strings.NewReader(data), size: int64(len(data))}
		s, err := f.sum([]span{{'I', 1, n}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if sum("a11b", 2) == sum("a111b", 3) {
		t.Error("values of two lengths match")
	}
}

// Not parallel: it counts what is allocated.
func TestHugeStreamIsNotUnpacked(t *testing.T) {
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write(make([]byte, 5<<23))
	w.Close()
	dict := "/Type /XRef /W [1 3 1] /Index [0 8388608] /Size 8 /Filter /FlateDecode"
	file := []byte("%PDF-1.7\n")
	at := len(file)
	file = fmt.Appendf(file, "1 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF\n", stream(dict, z.String()), at)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := hashOf(t, file)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; got != None || used > 16<<20 {
		t.Errorf("%q, %d bytes allocated", got, used)
	}
}

func replace(file []byte, old, new string) []byte {
	if !bytes.Contains(file, []byte(old)) {
		panic("not in the file: " + old)
	}
	return bytes.Replace(file, []byte(old), []byte(new), 1)
}

// noHash are files about which something is in doubt.
func noHash() map[string][]byte {
	with := func(change func(*doc)) []byte {
		d := sample()
		change(&d)
		return classic(d)
	}
	plain := classic(sample())
	offset := func(obj string) string { return fmt.Sprintf("%010d 00000 n", bytes.Index(plain, []byte(obj))) }
	long := "<" + strings.Repeat("A", 130) + ">"
	wide := "<" + strings.Repeat("A", 128) + ">"
	return map[string][]byte{
		"empty":                       nil,
		"not a PDF":                   []byte("hello"),
		"truncated":                   plain[:len(plain)-200],
		"signed":                      with(func(d *doc) { d.catalog = "/Perms << /DocMDP << /ByteRange [0 1 2 3] >> >>" }),
		"hybrid":                      with(func(d *doc) { d.trailer = "/XRefStm 9" }),
		"encrypted":                   with(func(d *doc) { d.trailer = "/Encrypt 9 0 R" }),
		"encrypted, escaped name":     with(func(d *doc) { d.trailer = "/Encr#79pt 9 0 R" }),
		"looped Prev":                 update(plain, sample(), len(plain)+len(sample().objects()[5])+16),
		"Prev to nowhere":             update(plain, sample(), 3),
		"script":                      with(func(d *doc) { d.catalog = "/OpenAction << /S /JavaScript /JS (x) >>" }),
		"XFA form":                    with(func(d *doc) { d.catalog = "/AcroForm << /XFA 9 0 R >>" }),
		"literal ID":                  with(func(d *doc) { d.id1 = "(abcdef)" }),
		"ID too long":                 with(func(d *doc) { d.id1 = long }),
		"date too long":               with(func(d *doc) { d.created = "(D:20240102030405+01'00'" + strings.Repeat("0", 30) + ")" }),
		"date of another form":        with(func(d *doc) { d.created = "(2 January 2024)" }),
		"date in hex":                 with(func(d *doc) { d.created = "<443A32303234>" }),
		"date as a reference":         with(func(d *doc) { d.created = "8 0 R" }),
		"XMP date of another form":    with(func(d *doc) { d.xmpDate = "today" }),
		"XMP ID too long":             with(func(d *doc) { d.xmpID = strings.Repeat("a", 129) }),
		"too much masked":             with(func(d *doc) { d.id1, d.id2, d.xmpID = wide, wide, strings.Repeat("a", 128) }),
		"Info used elsewhere":         with(func(d *doc) { d.catalog = "/Extra 6 0 R" }),
		"Info used elsewhere, spread": with(func(d *doc) { d.catalog = "/Extra [06\n\n0\tR]" }),
		"Info key twice":              with(func(d *doc) { d.info = "/ModDate (D:2024)" }),
		"offset of another object":    replace(plain, offset("6 0 obj"), offset("8 0 obj")),
		"offset inside an object":     replace(plain, offset("6 0 obj"), fmt.Sprintf("%010d 00000 n", bytes.Index(plain, []byte("6 0 obj"))+1)),
		"indirect Length":             replace(plain, fmt.Sprintf("/XML /Length %d", len(sample().xmp())), "/XML /Length 8 0 R"),
		"wrong Length":                replace(plain, fmt.Sprintf("/XML /Length %d", len(sample().xmp())), "/XML /Length 12"),
		"Info not closed":             replace(plain, ">>\nendobj\n7 0 obj", ">>\nendobi\n7 0 obj"),
		"date between angle brackets": with(func(d *doc) { d.created = "<D:2024>" }),
		"offset before the object":    replace(plain, offset("6 0 obj"), fmt.Sprintf("%010d 00000 n", bytes.Index(plain, []byte("6 0 obj"))-1)),
		"Length short of endstream":   replace(plain, fmt.Sprintf("/XML /Length %d", len(sample().xmp())), fmt.Sprintf("/XML /Length %d", len(sample().xmp())-19)),
		"another header":              replace(plain, "%PDF-1.7", "%ABC-1.7"),
		"another generation in table": replace(plain, offset("6 0 obj"), strings.Replace(offset("6 0 obj"), " 00000 ", " 00001 ", 1)),
		"indirect Length of nothing": replace(plain, stream("/Type /Metadata /Subtype /XML", sample().xmp()),
			fmt.Sprintf("%-*s", len(stream("/Type /Metadata /Subtype /XML", sample().xmp())), "<< /Type /Metadata /Subtype /XML /Length 8 0 R >>\nstream\nendstream")),
		"bytes after the end":          append(slices.Clone(plain), "more"...),
		"Info in an object stream":     replace(streamed(sample(), -1), "/Info 6 0 R", "/Info 40 0 R"),
		"stream of another predictor":  replace(streamed(sample(), 2), "/Predictor 12", "/Predictor  2"),
		"stream of another width":      replace(streamed(sample(), 2), "/Columns 5", "/Columns 4"),
		"stream of another filter":     replace(streamed(sample(), 2), "/FlateDecode", "/LZWDecode  "),
		"stream shorter than it says":  replace(streamed(sample(), -1), "/Index [0 13]", "/Index [0 14]"),
		"stream with too many entries": replace(streamed(sample(), -1), "/Index [0 13]", "/Index [0 99999999]"),
	}
}

func TestNoHashWhenInDoubt(t *testing.T) {
	t.Parallel()
	for name, file := range noHash() {
		if got := hashOf(t, file); got != None {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// A chain longer than any real file has is given up.
func TestTooManySections(t *testing.T) {
	t.Parallel()
	d := sample()
	d.id1, d.id2 = "<0>", "<0>" // or their bytes reach the limit on masking first
	file := classic(d)
	for range maxSections - 1 {
		file = update(file, d)
	}
	if hashOf(t, file) == None {
		t.Error("at the limit: no hash")
	}
	if got := hashOf(t, update(file, d)); got != None {
		t.Errorf("past the limit: %q", got)
	}
}

type broken struct{}

func (broken) ReadAt([]byte, int64) (int, error) { return 0, errors.New("disk") }

func TestReadFailureIsReported(t *testing.T) {
	t.Parallel()
	if h, err := Hash(broken{}, 100); h != None || err == nil {
		t.Errorf("%q, %v", h, err)
	}
}

func FuzzHash(f *testing.F) {
	for _, l := range layouts {
		f.Add(l.build(sample()))
	}
	f.Add(update(classic(sample()), stamped()))
	for _, file := range noHash() {
		f.Add(file)
	}
	f.Fuzz(func(t *testing.T, file []byte) {
		h := hashOf(t, file)
		if h != None && len(h) != len(None)+64 {
			t.Errorf("%q", h)
		}
	})
}

var refusedNames = []string{"/ByteRange", "/JavaScript", "/JS", "/XFA"}

// nameEnds is every byte of white space and every delimiter of PDF.
const nameEnds = "\x00\t\n\f\r ()<>[]{}/%"

// The bytes of a name turn up by chance in compressed data.
func TestBytesThatOnlyBeginANameStillHash(t *testing.T) {
	t.Parallel()
	for _, name := range refusedNames {
		d := sample()
		d.picture = "\x9c" + name + "x\x1f" + name + "\x8f\x0b" + name + "#"
		if hashOf(t, classic(d)) == None {
			t.Errorf("%s: no hash", name)
		}
	}
}

func TestAWholeNameGivesNoHash(t *testing.T) {
	t.Parallel()
	for _, name := range refusedNames {
		for _, end := range []byte(nameEnds) {
			d := sample()
			d.picture = name + "x " + name + string(end) // a near miss first
			if got := hashOf(t, classic(d)); got != None {
				t.Errorf("%s before %q: %q", name, end, got)
			}
		}
	}
}

// The file is searched in pieces of 64 KiB.
func TestNameAtTheEdgeOfAPiece(t *testing.T) {
	t.Parallel()
	const piece = 64 << 10
	for _, name := range refusedNames {
		for at := piece - len(name) - 2; at <= piece+1; at++ {
			for after, want := range map[string]error{"": errDoubt, "(": errDoubt, "x": nil} {
				data := strings.Repeat(".", at) + name + after
				f := &file{r: strings.NewReader(data), size: int64(len(data))}
				if err := f.without(refusedNames...); err != want {
					t.Errorf("%s%q at %d: %v", name, after, at, err)
				}
			}
		}
	}
}
