package stamps

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// doc is what differs between the sample documents. The object numbers are
// fixed: 1 catalog, 2 pages, 3 page, 4 content, 5 metadata, 6 info, 7 link,
// 8 note, 9 picture, 10 attachment, 11 form field, 12 second page.
type doc struct {
	created, modified, id1, id2 string // as written, delimiters included
	xmpDate, xmpID, title       string
	text, link, note, noteDate  string
	picture, attachment, field  string
	meta                        string         // what says the metadata is readable XML
	info, catalog, trailer      string         // extra entries
	kids                        string         // the pages in their order
	other                       map[int]string // objects in place of the usual ones
	level                       int            // of compression
	wide                        int            // bytes more in the first field of a cross-reference stream
	afterPack, afterTable       string         // follows the compressed data
}

func sample() doc {
	return doc{
		created: "(D:20240102030405+01'00')", modified: "(D:20240102030405Z)",
		id1: "<0123456789ABCDEF0123456789ABCDEF>", id2: "<FEDCBA9876543210FEDCBA9876543210>",
		xmpDate: "2024-01-02T03:04:05+01:00", xmpID: "uuid:11111111-2222-3333-4444-555555555555",
		title: "Water bill", text: "Due on 1 March", link: "https://example.com/pay",
		note: "Paid", noteDate: "D:20240101", picture: "\x01\x02\x03", attachment: "a,b\n1,2", field: "Alex",
		meta: "/Subtype /XML", kids: "3 0 R 12 0 R", level: zlib.DefaultCompression,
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
	all := []string{
		"<< /Type /Catalog /Pages 2 0 R /Metadata 5 0 R " + d.catalog + " >>",
		"<< /Type /Pages /Kids [" + d.kids + "] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Annots [7 0 R 8 0 R 11 0 R] >>",
		stream("", "BT ("+d.text+") Tj ET"),
		stream("/Type /Metadata "+d.meta, d.xmp()),
		"<< /Producer (Made up \\(1) /CreationDate " + d.created + " /ModDate " + d.modified + " " + d.info + " >>",
		"<< /Type /Annot /Subtype /Link /A << /S /URI /URI (" + d.link + ") >> >>",
		"<< /Type /Annot /Subtype /Text /Contents (" + d.note + ") /M (" + d.noteDate + ") >>",
		stream("/Type /XObject /Subtype /Image", d.picture),
		stream("/Type /EmbeddedFile", d.attachment),
		"<< /Type /Annot /Subtype /Widget /FT /Tx /V (" + d.field + ") >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 10 10] >>",
	}
	for num, o := range d.other {
		all[num-1] = o
	}
	return all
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
		obj, d.trailerEntries(13), old, at)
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
			plain = append(append(plain, make([]byte, d.wide)...), r...)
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
	dict := fmt.Sprintf("/Type /XRef /W [%d 3 1] /Index [0 %d] /Filter /FlateDecode %s %s", 1+d.wide, len(rows), parms, d.trailerEntries(len(rows)))
	fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF\n", len(rows)-1, stream(dict, z.String()), at)
	return b.Bytes()
}

var inUseRow = regexp.MustCompile(`\d{10} 00000 n`)

// linearized writes the document with a table after its first object and another
// at its end. startxref leads to the first or the last. off is by how much the
// length it gives is wrong, extra goes into its first object.
func linearized(d doc, first bool, off int, extra string) []byte {
	const header = "%PDF-1.7\n"
	plain := classic(d)
	at := startxref(plain)
	table := plain[at:bytes.LastIndex(plain, []byte("startxref"))]
	head := func(length int) string {
		return fmt.Sprintf("%s13 0 obj\n<< /Linearized 1 /L %010d %s >>\nendobj\n", header, length, extra)
	}
	start := len(head(0))
	moved := start + len(table) - len(header)
	table = inUseRow.ReplaceAllFunc(table, func(row []byte) []byte {
		var n int
		fmt.Sscanf(string(row), "%d", &n)
		return fmt.Appendf(nil, "%010d 00000 n", n+moved)
	})
	last := at + moved
	if !first {
		start = last
	}
	end := fmt.Sprintf("startxref\n%d\n%%%%EOF\n", start)
	size := last + len(table) + len(end)
	return slices.Concat([]byte(head(size+off)), table, plain[len(header):at], table, []byte(end))
}

func deflated(data []byte, level int) string {
	var z bytes.Buffer
	w, err := zlib.NewWriterLevel(&z, level)
	if err != nil {
		panic(err)
	}
	w.Write(data)
	w.Close()
	return z.String()
}

// packed writes the document with all but the streams in an object stream, 13,
// whose content edit may change. extra goes into its dictionary.
func packed(d doc, extra string, edit func([]byte) []byte) []byte {
	b := bytes.NewBufferString("%PDF-1.7\n")
	rows := make([]byte, 5*15)
	row := func(num, kind, second, third int) {
		copy(rows[5*num:], []byte{byte(kind), byte(second >> 16), byte(second >> 8), byte(second), byte(third)})
	}
	var head, body string
	count := 0
	for i, o := range d.objects() {
		if strings.Contains(o, "\nstream\n") {
			row(i+1, 1, b.Len(), 0)
			fmt.Fprintf(b, "%d 0 obj\n%s\nendobj\n", i+1, o)
			continue
		}
		row(i+1, 2, 13, count)
		head += fmt.Sprintf("%d %d ", i+1, len(body))
		body += o + "\n"
		count++
	}
	inner := []byte(head + body)
	if edit != nil {
		inner = edit(inner)
	}
	row(13, 1, b.Len(), 0)
	fmt.Fprintf(b, "13 0 obj\n%s\nendobj\n", stream(fmt.Sprintf("/Type /ObjStm /N %d /First %d /Filter /FlateDecode %s", count, len(head), extra), deflated(inner, d.level)+d.afterPack))
	at := b.Len()
	row(14, 1, at, 0)
	fmt.Fprintf(b, "14 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF\n",
		stream("/Type /XRef /W [1 3 1] /Filter /FlateDecode "+d.trailerEntries(15), deflated(rows, d.level)+d.afterTable), at)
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
	{"object stream", func(d doc) []byte { return packed(d, "", nil) }},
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
		one, two := l.build(sample()), l.build(stamped())
		if l.name == "object stream" && len(one) == len(two) {
			t.Error("the packed dates compress to one length, which proves nothing")
		}
		a, b := hashOf(t, one), hashOf(t, two)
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
		"text":                   func(d *doc) { d.text = "Due on 2 March" },
		"date printed on page":   func(d *doc) { d.text = "Due on 1 April" },
		"picture":                func(d *doc) { d.picture = "\x01\x02\x04" },
		"link":                   func(d *doc) { d.link = "https://example.com/pat" },
		"note":                   func(d *doc) { d.note = "Owed" },
		"date of a note":         func(d *doc) { d.noteDate = "D:20250101" },
		"attachment":             func(d *doc) { d.attachment = "a,b\n1,3" },
		"form value":             func(d *doc) { d.field = "Sam " },
		"page order":             func(d *doc) { d.kids = "12 0 R 3 0 R" },
		"title in the metadata":  func(d *doc) { d.title = "Water Bill" },
		"date of another length": func(d *doc) { d.created = "(D:20240102030405)" },
		"ID of another length":   func(d *doc) { d.id1 = "<0123>" },
	}
	for _, l := range layouts[:3] {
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
	if x, y := hashOf(t, update(classic(d), sample())), hashOf(t, update(classic(e), sample())); x == None || x == y {
		t.Errorf("an object only an older revision holds: %q and %q", x, y)
	}
	// Which revision the file ends on decides what a reader shows.
	newest := update(classic(d), e)
	ending := func(at int) []byte {
		return fmt.Appendf(slices.Clone(newest[:bytes.LastIndex(newest, []byte("startxref"))]), "startxref\n%d\n%%%%EOF\n", at)
	}
	if x, y := hashOf(t, ending(startxref(newest))), hashOf(t, ending(startxref(classic(d)))); x == None || x == y {
		t.Errorf("the newest and the first revision: %q and %q", x, y)
	}
	// An earlier revision is not what a reader shows, so its dates still count.
	old := sample()
	old.created = stamped().created
	if c := hashOf(t, update(classic(old), sample())); c == None || c == a {
		t.Errorf("dates of a replaced revision: %q", c)
	}
}

func TestOnlyReadableMetadataIsMasked(t *testing.T) {
	t.Parallel()
	for name, d := range map[string]doc{
		"not compressed though it says so": {meta: "/Subtype /XML /Filter /FlateDecode"},
		"not XML":                          {meta: "/Subtype /Other"},
		"an attachment too":                {meta: "/Subtype /XML", catalog: "/AF [5 0 R]"},
	} {
		a, b := sample(), sample()
		a.meta, b.meta, a.catalog, b.catalog = d.meta, d.meta, d.catalog, d.catalog
		b.xmpDate = stamped().xmpDate
		if x, y := hashOf(t, classic(a)), hashOf(t, classic(b)); x == None || x == y {
			t.Errorf("%s: %q and %q", name, x, y)
		}
	}
}

// apart is d with its two dates in objects of their own, 12 and 9, as some
// generators write them.
func apart(d doc) doc {
	d.kids = "3 0 R"
	d.other = map[int]string{12: d.created, 9: d.modified}
	d.created, d.modified = "12 0 R", "9 0 R"
	return d
}

func TestDatesInObjectsOfTheirOwn(t *testing.T) {
	t.Parallel()
	for _, l := range layouts[:3] {
		a, b := hashOf(t, l.build(apart(sample()))), hashOf(t, l.build(apart(stamped())))
		if a == None || a != b {
			t.Errorf("%s: only the stamps differ: %q and %q", l.name, a, b)
		}
		for name, change := range map[string]func(*doc){
			"in the catalog too":    func(d *doc) { d.catalog = "/Extra 12 0 R" },
			"shown on a page":       func(d *doc) { d.other[8] = "<< /Type /Annot /Subtype /Text /Contents 12 0 R >>" },
			"the title too":         func(d *doc) { d.info = "/Title 12 0 R" },
			"in the trailer too":    func(d *doc) { d.trailer = "/Extra 12 0 R" },
			"of another generation": func(d *doc) { d.created = "12 1 R" },
			"not a date alone":      func(d *doc) { d.other[12] = "[" + d.other[12] + "]" },
			"of another form":       func(d *doc) { d.other[12] = strings.Replace(d.other[12], "D:", "on ", 1) },
		} {
			one, two := sample(), sample()
			two.created = stamped().created
			one, two = apart(one), apart(two)
			change(&one)
			change(&two)
			if x, y := hashOf(t, l.build(one)), hashOf(t, l.build(two)); x == None || x == y {
				t.Errorf("%s, %s: %q and %q", l.name, name, x, y)
			}
		}
	}
}

func TestMetadataIDInBase64(t *testing.T) {
	t.Parallel()
	a, b := sample(), sample()
	a.xmpID, b.xmpID = "AAEC/+8gISIjJCUmJygpKg==", "Kikp+CcmJSQjIiEgAv8B/w=="
	if x, y := hashOf(t, classic(a)), hashOf(t, classic(b)); x == None || x != y {
		t.Errorf("%q and %q", x, y)
	}
}

func TestCompressedMetadata(t *testing.T) {
	t.Parallel()
	build := func(d doc) []byte {
		d.other = map[int]string{5: stream("/Type /Metadata /Subtype /XML /Filter /FlateDecode", deflated([]byte(d.xmp()), d.level))}
		return classic(d)
	}
	a, b := hashOf(t, build(sample())), hashOf(t, build(stamped()))
	if a == None || a != b {
		t.Errorf("only the stamps differ: %q and %q", a, b)
	}
	d := sample()
	d.title = "Water Bill"
	if c := hashOf(t, build(d)); c == None || c == a {
		t.Errorf("another title: %q", c)
	}
}

// The offsets and lengths move with it, those of older revisions too.
func TestHowWellItIsCompressedDoesNotCount(t *testing.T) {
	t.Parallel()
	a, b := sample(), sample()
	b.level = zlib.NoCompression
	x, y := update(packed(a, "", nil), a), update(packed(b, "", nil), b)
	if len(x) == len(y) {
		t.Fatal("nothing moved")
	}
	if x, y := hashOf(t, x), hashOf(t, y); x == None || x != y {
		t.Errorf("%q and %q", x, y)
	}
}

func TestBytesAfterCompressedDataCount(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*doc, string){
		"object stream": func(d *doc, s string) { d.afterPack = s },
		"table":         func(d *doc, s string) { d.afterTable = s },
	} {
		a, b := sample(), sample()
		set(&a, "x")
		set(&b, "y")
		if x, y := hashOf(t, packed(a, "", nil)), hashOf(t, packed(b, "", nil)); x == None || x == y {
			t.Errorf("%s: %q and %q", name, x, y)
		}
	}
}

func TestEveryOffsetIsAPlaceOfItsOwn(t *testing.T) {
	t.Parallel()
	seen := map[string]int64{}
	for off := range int64(12) {
		f := &file{r: strings.NewReader("0123456789"), size: 10,
			spans: []span{stamp('C', 2, 2), stamp('M', 6, 2), {kind: pointer, off: 9, len: 1, to: []int64{off}}}}
		sum, err := f.sum()
		if inside := off == 3 || off == 7 || off > 10; inside != (err != nil) {
			t.Errorf("%d: %v", off, err)
		}
		if other, twice := seen[string(sum)]; twice && err == nil {
			t.Errorf("%d and %d are one place", off, other)
		}
		seen[string(sum)] = off
	}
}

// The length may be an object of its own, which may be packed.
func TestLengthElsewhere(t *testing.T) {
	t.Parallel()
	of := func(build func(doc) []byte, d doc, length string) string {
		d.kids = "3 0 R"
		d.other = map[int]string{9: "<< /Type /XObject /Length 12 0 R >>\nstream\n" + d.picture + "\nendstream", 12: length}
		return hashOf(t, build(d))
	}
	for _, l := range layouts[:3] {
		if a, b := of(l.build, sample(), "3"), of(l.build, stamped(), "3"); a == None || a != b {
			t.Errorf("%s: %q and %q", l.name, a, b)
		}
		if got := of(l.build, sample(), "2"); got != None {
			t.Errorf("%s: a wrong length: %q", l.name, got)
		}
	}
}

// unbracketed is the document with object 12 a stream that has neither the
// brackets of its dictionary nor an end, as one generator writes.
func unbracketed(d doc, start string) []byte {
	d.other = map[int]string{12: start + "\n6\x00\x00\x00"}
	return replace(classic(d), "\x00\nendobj\nxref", "\x00\x00\x00\x00\x00\x00\x00\x00\x00xref")
}

func TestStreamWithoutBracketsThatNothingRefersTo(t *testing.T) {
	t.Parallel()
	of := func(d doc, start string) string {
		d.kids = "3 0 R"
		return hashOf(t, unbracketed(d, start))
	}
	const start = "/Marker 948 /Type/Extra stream"
	a := of(sample(), start)
	if b := of(stamped(), start); a == None || a != b {
		t.Errorf("only the stamps differ: %q and %q", a, b)
	}
	if b := of(sample(), "/Marker 947 /Type/Extra stream"); b == None || b == a {
		t.Errorf("another number in it: %q", b)
	}
	for _, other := range []string{"/Marker 948 /Type/Extra", "/Marker [948] /Type/Extra stream", "948 /Type/Extra stream", "/Marker true /Type/Extra stream", "/Marker 948 /JS/Extra stream"} {
		if got := of(sample(), other); got != None {
			t.Errorf("%s: %q", other, got)
		}
	}
	// A reader that opens it may take it any way it likes.
	if got := hashOf(t, unbracketed(sample(), start)); got != None {
		t.Errorf("shown as a page: %q", got)
	}
}

func TestMaskedLengthCounts(t *testing.T) {
	t.Parallel()
	sum := func(data string, n int64) string {
		f := &file{r: strings.NewReader(data), size: int64(len(data)), spans: []span{stamp('I', 1, n)}}
		s, err := f.sum()
		if err != nil {
			t.Fatal(err)
		}
		return string(s)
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
	wide := "<" + strings.Repeat("A", 128) + ">"
	inPack := func(old, new string) []byte {
		return packed(sample(), "", func(inner []byte) []byte { return replace(inner, old, fmt.Sprintf("%-*s", len(old), new)) })
	}
	infoAt := strings.Fields(string(packedHead()))[7]
	nested := sample()
	nested.text = "6 0 obj\n<< /CreationDate (D:2024) >>\nendobj\n"
	shown := classic(nested)
	own := fmt.Sprintf("%010d 00000 n", bytes.LastIndex(shown, []byte("6 0 obj")))
	padded := sample()
	padded.trailer = "/Extra /PPPPPPPPPPPP"
	quoted := replace(linearized(padded, true, 0, "/Extra /P"), "/P >>\nendobj\n", "(    \nendobj\n")
	quoted = replace(quoted, "/Extra /PPPPPPPPPPPP >>", ">>) >>         endobj  ")
	return map[string][]byte{
		"Info inside a page's text":       replace(shown, own, fmt.Sprintf("%010d 00000 n", bytes.Index(shown, []byte("6 0 obj")))),
		"Info used elsewhere, comment":    with(func(d *doc) { d.catalog = "/Extra 6 %x\n0 R" }),
		"Info used elsewhere, packed":     packed(func() doc { d := sample(); d.catalog = "/Extra 6 0 R"; return d }(), "", nil),
		"packed object that is another":   inPack("7 "+strings.Fields(string(packedHead()))[9], "7 "+infoAt),
		"packed object of another number": inPack(" 7 ", " 9 "),
		"comment for a stream's data":     replace(with(func(d *doc) { d.picture = "%ab" }), "/Image /Length 3", "/Image /Length 0"),
		"stream not closed":               replace(plain, "endstream\nendobj", "endstream\nendobi"),
		"object stream that extends":      packed(sample(), "/Extends 4 0 R", nil),
		"object stream shown on a page":   packed(func() doc { d := sample(); d.kids = "3 0 R 13 0 R"; return d }(), "", nil),
		"table shown on a page":           packed(func() doc { d := sample(); d.kids = "3 0 R 14 0 R"; return d }(), "", nil),
		"object stream too large":         packed(sample(), "", func(inner []byte) []byte { return append(inner, bytes.Repeat([]byte(" "), maxUnpacked)...) }),
		"script, escaped name":            with(func(d *doc) { d.catalog = "/OpenAction << /S /J#61vaScript >>" }),
		"script, packed":                  packed(func() doc { d := sample(); d.catalog = "/OpenAction << /S /JavaScript >>"; return d }(), "", nil),
		"reference to what is not there":  replace(plain, offset("12 0 obj"), "0000000000 00000 n"),
		"a space to some, before number":  with(func(d *doc) { d.catalog = "/Extra /Some\xff6\xff0\xffR" }),
		"a space to some, after a script": with(func(d *doc) { d.catalog = "/OpenAction << /S /JavaScript\x80 >>" }),
		"comment in the table":            replace(plain, "\n0 13\n", "\n0 13 %\n"),
		"NUL in the table":                replace(plain, "65535 f \n", "65535 f\x00\n"),
		"row of 19 bytes":                 replace(plain, "65535 f \n", "65535 f\n"),
		"last row of 19 bytes":            replace(plain, "n \ntrailer", "n\ntrailer"),
		"row with its second field moved": replace(plain, "0000000000 65535 f \n", "0000000000  5535 f \n"),
		"row with its last field moved":   replace(plain, "0000000000 65535 f \n", "0000000000 65535  f\n"),
		"linearized, from the last table": linearized(sample(), false, 0, ""),
		"linearized, end in a string":     linearized(sample(), true, 0, "/Extra (endobj)"),
		"linearized, table in a string":   quoted,
		"linearized, length unclear":      replace(linearized(sample(), false, 0, ""), "/L 0", "/L +"),
		"no Size":                         replace(plain, "/Size 13", ""),
		"Size beyond any reader":          replace(plain, "/Size 13", "/Size 99999999"),
		"number beyond any reader":        replace(plain, "trailer", "99999999 1\n0000000000 00000 f \ntrailer"),
		"table that is object 0":          replace(streamed(sample(), -1), "\n13 0 obj", "\n0 0  obj"),
		"wide first field":                streamed(func() doc { d := sample(); d.wide = maxType; return d }(), -1),
		"startxref in a longer word":      replace(plain, "\nstartxref", "\nxstartxref"),
		"startxref and a tab":             replace(plain, "startxref\n", "startxref\t"),
		"no end after startxref":          replace(plain, "%%EOF\n", ""),
		"empty":                           nil,
		"not a PDF":                       []byte("hello"),
		"truncated":                       plain[:len(plain)-200],
		"signed":                          with(func(d *doc) { d.catalog = "/Perms << /DocMDP << /ByteRange [0 1 2 3] >> >>" }),
		"hybrid":                          with(func(d *doc) { d.trailer = "/XRefStm 9" }),
		"encrypted":                       with(func(d *doc) { d.trailer = "/Encrypt 9 0 R" }),
		"encrypted, escaped name":         with(func(d *doc) { d.trailer = "/Encr#79pt 9 0 R" }),
		"looped Prev":                     update(plain, sample(), len(plain)+len(sample().objects()[5])+16),
		"Prev to nowhere":                 update(plain, sample(), 3),
		"script":                          with(func(d *doc) { d.catalog = "/OpenAction << /S /JavaScript /JS (x) >>" }),
		"XFA form":                        with(func(d *doc) { d.catalog = "/AcroForm << /XFA 9 0 R >>" }),
		"too much masked":                 with(func(d *doc) { d.id1, d.id2, d.xmpID = wide, wide, strings.Repeat("a", 128) }),
		"Info used elsewhere":             with(func(d *doc) { d.catalog = "/Extra 6 0 R" }),
		"Info used elsewhere, spread":     with(func(d *doc) { d.catalog = "/Extra [06\n\n0\tR]" }),
		"Info key twice":                  with(func(d *doc) { d.info = "/ModDate (D:2024)" }),
		"offset of another object":        replace(plain, offset("6 0 obj"), offset("8 0 obj")),
		"offset inside an object":         replace(plain, offset("6 0 obj"), fmt.Sprintf("%010d 00000 n", bytes.Index(plain, []byte("6 0 obj"))+1)),
		"indirect Length":                 replace(plain, fmt.Sprintf("/XML /Length %d", len(sample().xmp())), "/XML /Length 8 0 R"),
		"wrong Length":                    replace(plain, fmt.Sprintf("/XML /Length %d", len(sample().xmp())), "/XML /Length 12"),
		"Info not closed":                 replace(plain, ">>\nendobj\n7 0 obj", ">>\nendobi\n7 0 obj"),
		"offset before the object":        replace(plain, offset("6 0 obj"), fmt.Sprintf("%010d 00000 n", bytes.Index(plain, []byte("6 0 obj"))-1)),
		"Length short of endstream":       replace(plain, fmt.Sprintf("/XML /Length %d", len(sample().xmp())), fmt.Sprintf("/XML /Length %d", len(sample().xmp())-19)),
		"another header":                  replace(plain, "%PDF-1.7", "%ABC-1.7"),
		"another generation in table":     replace(plain, offset("6 0 obj"), strings.Replace(offset("6 0 obj"), " 00000 ", " 00001 ", 1)),
		"indirect Length of nothing": replace(plain, stream("/Type /Metadata /Subtype /XML", sample().xmp()),
			fmt.Sprintf("%-*s", len(stream("/Type /Metadata /Subtype /XML", sample().xmp())), "<< /Type /Metadata /Subtype /XML /Length 8 0 R >>\nstream\nendstream")),
		"stream of another predictor":  replace(streamed(sample(), 2), "/Predictor 12", "/Predictor  2"),
		"stream of another width":      replace(streamed(sample(), 2), "/Columns 5", "/Columns 4"),
		"stream of another filter":     replace(streamed(sample(), 2), "/FlateDecode", "/LZWDecode  "),
		"stream shorter than it says":  replace(streamed(sample(), -1), "/Index [0 14]", "/Index [0 15]"),
		"stream with too many entries": replace(streamed(sample(), -1), "/Index [0 14]", "/Index [0 99999999]"),
	}
}

// lacking is the sample with a reference to an object that is not there.
func lacking(num int) doc {
	d := sample()
	d.catalog = fmt.Sprintf("/Extra %d 0 R", num)
	return d
}

func TestReferenceToWhatIsNotThereIsNull(t *testing.T) {
	t.Parallel()
	for _, l := range layouts[:3] {
		hashes := map[string]bool{}
		for _, num := range []int{0, 98, 99} { // the first is free, the others unheard of
			one, two := lacking(num), stamped()
			two.catalog = one.catalog
			a, b := hashOf(t, l.build(one)), hashOf(t, l.build(two))
			if a == None || a != b {
				t.Errorf("%s, %d: %q and %q", l.name, num, a, b)
			}
			hashes[a] = true
		}
		if len(hashes) != 3 {
			t.Errorf("%s: another missing number gives the same hash", l.name)
		}
	}
}

// Some readers search a file that lacks an object, and take what they find in
// place of any other object too.
func TestNoHashWhereASearchForWhatIsNotThereFindsMore(t *testing.T) {
	t.Parallel()
	const found = "3 0 obj <<>> endobj"
	unused := lacking(99)
	unused.other = map[int]string{9: stream("/Type /ObjStm /N 1 /First 5", "99 0 null")}
	files := map[string][]byte{
		"replaced object":          update(classic(lacking(99)), lacking(99)),
		"replaced, in a stream":    update(packed(lacking(99), "", nil), lacking(99)),
		"object stream not in use": classic(unused),
	}
	const info = "/Info 6 0 R"
	nowhere := func(file []byte) []byte { return replace(file, info, "/Info 99 0 R") }
	files["Info of an older trailer"] = update(nowhere(classic(sample())), sample())
	for name, edit := range map[string]func([]byte) []byte{
		"Info not there":             nowhere,
		"Info of another generation": func(file []byte) []byte { return replace(file, info, "/Info 6 1 R") },
		"Info without an offset": func(file []byte) []byte {
			return replace(replace(file, info, "/Info 13 0 R"), "trailer", "13 1\n0000000000 00000 n \ntrailer")
		},
		"object of another generation": func(file []byte) []byte { return replace(file, "/Pages 2 0 R", "/Pages 2 1 R") },
	} {
		d := sample()
		if hashOf(t, edit(classic(d))) == None {
			t.Errorf("%s: no hash though nothing is to be found", name)
		}
		d.text = found
		files[name] = edit(classic(d))
	}
	for name, set := range map[string]func(*doc, string){
		"page":       func(d *doc, s string) { d.text = s },
		"note":       func(d *doc, s string) { d.note = s },
		"masked ID":  func(d *doc, s string) { d.id1 = "(" + s + ")" },
		"attachment": func(d *doc, s string) { d.attachment = s },
	} {
		d := lacking(99)
		set(&d, strings.ReplaceAll(found, " ", "_"))
		if hashOf(t, classic(d)) == None {
			t.Errorf("%s: no hash though nothing is to be found", name)
		}
		set(&d, found)
		files[name] = classic(d)
	}
	for _, space := range []string{"\x00", "\t", "\n", "\v", "\f", "\r", "\x80", "\xff", " %\n"} {
		d := lacking(99)
		d.text = "3 0" + space + "obj"
		files[fmt.Sprintf("after %q", space)] = classic(d)
	}
	for name, file := range files {
		if got := hashOf(t, file); got != None {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func packedHead() (head []byte) {
	packed(sample(), "", func(inner []byte) []byte { head = inner; return inner })
	return head
}

// What does not look like a stamp is compared as it stands, not left out.
func TestStampOfAnotherFormCounts(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(d *doc, n string){
		"ID too long":              func(d *doc, n string) { d.id1 = "<" + strings.Repeat("A", 129) + n + ">" },
		"literal ID too long":      func(d *doc, n string) { d.id1 = "(" + strings.Repeat("A", 64) + n + ")" },
		"date too long":            func(d *doc, n string) { d.created = "(D:20240102030405+01'00'" + strings.Repeat("0", 30) + n + ")" },
		"date of another form":     func(d *doc, n string) { d.created = "(" + n + " January 2024)" },
		"date in hex":              func(d *doc, n string) { d.created = "<443A3230323" + n + ">" },
		"date as a reference":      func(d *doc, n string) { d.created = n + " 0 R" },
		"date in angle brackets":   func(d *doc, n string) { d.created = "<D:202" + n + ">" },
		"XMP date of another form": func(d *doc, n string) { d.xmpDate = "today " + n },
		"XMP ID too long":          func(d *doc, n string) { d.xmpID = strings.Repeat("a", 128) + n },
	} {
		a, b := sample(), sample()
		set(&a, "1")
		set(&b, "2")
		if x, y := hashOf(t, classic(a)), hashOf(t, classic(b)); x == None || x == y {
			t.Errorf("%s: %q and %q", name, x, y)
		}
	}
	plain := classic(sample())
	if x, y := hashOf(t, append(slices.Clone(plain), "<!-- 1 -->"...)), hashOf(t, append(slices.Clone(plain), "<!-- 2 -->"...)); x == None || x == y {
		t.Errorf("bytes after the end: %q and %q", x, y)
	}
}

// The bytes that need an escape differ from ID to ID, and so does the length.
func TestLiteralID(t *testing.T) {
	t.Parallel()
	of := func(id string) string {
		d := sample()
		d.id1, d.id2 = id, id
		return hashOf(t, classic(d))
	}
	a := of("(0123456789abcdef)")
	if b := of("(\\(\\)\\\\\\0012\\0074()\xff\x00abcde)"); a == None || a != b {
		t.Errorf("only the ID differs: %q and %q", a, b)
	}
	if b := of("(0123456789abcde)"); b == None || b == a {
		t.Errorf("an ID one byte shorter: %q", b)
	}
}

// An entry without an object is no reason for doubt while nothing refers to it.
func TestEntryAtOffsetZero(t *testing.T) {
	t.Parallel()
	build := func(d doc) []byte {
		d.kids = "3 0 R"
		file := classic(d)
		at := fmt.Sprintf("%010d 00000 n", bytes.Index(file, []byte("12 0 obj")))
		return replace(file, at, "0000000000 00000 n")
	}
	if a, b := hashOf(t, build(sample())), hashOf(t, build(stamped())); a == None || a != b {
		t.Errorf("%q and %q", a, b)
	}
}

// inflated is what the compressed streams of a file hold.
func inflated(file []byte) string {
	var all strings.Builder
	for _, part := range bytes.Split(file, []byte("\nstream\n"))[1:] {
		if z, err := zlib.NewReader(bytes.NewReader(part)); err == nil {
			if _, err := io.Copy(&all, z); err != nil {
				return "broken"
			}
		}
	}
	return all.String()
}

func TestAnyOtherByteChangesTheHash(t *testing.T) {
	t.Parallel()
	d := sample()
	stamps := []string{d.created[1 : len(d.created)-1], d.modified[1 : len(d.modified)-1], d.id1[1:33], d.id2[1:33], d.xmpDate, d.xmpID}
	sweep := func(name string, data []byte, hash func([]byte) string) {
		want := hash(data)
		if want == None {
			t.Fatalf("%s: no hash", name)
		}
		masked := make([]bool, len(data))
		for _, s := range stamps {
			for at := 0; ; at++ {
				i := bytes.Index(data[at:], []byte(s))
				if i < 0 {
					break
				}
				at += i
				for j := range len(s) {
					masked[at+j] = true
				}
			}
		}
		content := inflated(data)
		for i := range data {
			for _, bit := range []byte{1, 4, 16, 128} {
				data[i] ^= bit
				// A few bits of compressed data only fill up a byte.
				if hash(data) == want && !masked[i] && (content == "" || inflated(data) != content) {
					t.Errorf("%s: byte %d may change by %d", name, i, bit)
				}
				data[i] ^= bit
			}
		}
	}
	whole := func(file []byte) string { return hashOf(t, file) }
	sweep("table", classic(d), whole)
	sweep("dates apart", classic(apart(d)), whole)
	sweep("update", update(classic(d), d)[len(classic(d)):], func(end []byte) string { return hashOf(t, append(classic(d), end...)) })
	sweep("object stream", packed(d, "", nil), whole)
	sweep("unpacked", slices.Clone(packedHead()), func(inner []byte) string {
		return hashOf(t, packed(d, "", func([]byte) []byte { return inner }))
	})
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

// Being linearized is no doubt where every reader starts from the same table.
func TestLinearized(t *testing.T) {
	t.Parallel()
	for name, file := range map[string][]byte{
		"from its first table":    linearized(sample(), true, 0, ""),
		"no longer of its length": linearized(sample(), false, 1, ""),
	} {
		if hashOf(t, file) == None {
			t.Errorf("%s: no hash", name)
		}
	}
}

func TestWideFirstFieldAtTheLimit(t *testing.T) {
	t.Parallel()
	d := sample()
	d.wide = maxType - 1
	if hashOf(t, streamed(d, -1)) == None {
		t.Error("no hash")
	}
}

// reads counts the bytes read of a file.
type reads struct {
	*bytes.Reader
	n int
}

func (r *reads) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.Reader.ReadAt(p, off)
	r.n += n
	return n, err
}

// Many parts of a file may lie over the same bytes, each read from its start.
func TestSharedBytesAreNotReadForEachThatSharesThem(t *testing.T) {
	t.Parallel()
	const many, most = 300, 20
	filler := strings.Repeat("0 ", 1<<15)
	table := func(b *bytes.Buffer, offs []int) []byte {
		at := b.Len()
		fmt.Fprintf(b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
		for _, off := range offs {
			fmt.Fprintf(b, "%010d 00000 n \n", off)
		}
		fmt.Fprintf(b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, at)
		return b.Bytes()
	}
	behind := func(shared string) func(b *bytes.Buffer) []byte {
		return func(b *bytes.Buffer) []byte {
			var offs []int
			for i := range many {
				offs = append(offs, b.Len())
				fmt.Fprintf(b, "%d 0 obj %%", i+1)
			}
			fmt.Fprintf(b, "%s\n%s\n", filler, shared)
			return table(b, offs)
		}
	}
	files := map[string]func(b *bytes.Buffer) []byte{
		"objects behind one another's comment":         behind("0\nendobj"),
		"streams behind one another's comment":         behind(stream("", "") + "\nendobj"),
		"streams without brackets, behind one another": behind("/Marker 1 stream"),
		"one length behind a comment": func(b *bytes.Buffer) []byte {
			offs := []int{b.Len()}
			fmt.Fprintf(b, "1 0 obj %%%s\n0\nendobj\n", filler)
			for i := range many {
				offs = append(offs, b.Len())
				fmt.Fprintf(b, "%d 0 obj\n<< /Length 1 0 R >>\nstream\n\nendstream\nendobj\n", i+2)
			}
			return table(b, offs)
		},
		"tables in one another's trailer": func(b *bytes.Buffer) []byte {
			first := b.Len()
			for i := range maxSections {
				if i > 0 {
					fmt.Fprintf(b, "/Prev %06d /Extra (", b.Len()+len("/Prev 000000 /Extra ("))
				}
				b.WriteString("xref\n0 0\ntrailer\n<< /Size 1 /Root 1 0 R ")
			}
			fmt.Fprintf(b, "/Extra (%s)%s >>\nstartxref\n%d\n%%%%EOF\n", filler, strings.Repeat(" >>)", maxSections-1), first)
			return b.Bytes()
		},
	}
	for name, build := range files {
		file := build(bytes.NewBufferString("%PDF-1.7\n"))
		r := &reads{Reader: bytes.NewReader(file)}
		if _, err := Hash(r, int64(len(file))); err != nil {
			t.Fatal(err)
		}
		if r.n > most*len(file) {
			t.Errorf("%s: read %d times over", name, r.n/len(file))
		}
	}
}

// All trailers are held at once, so one limit is for all of them.
func TestTrailersTooLargeTogether(t *testing.T) {
	t.Parallel()
	large := sample()
	large.trailer = "/Extra [" + strings.Repeat("0 ", maxTokens/2) + "]"
	if hashOf(t, update(classic(large), sample())) == None {
		t.Error("one large trailer: no hash")
	}
	if got := hashOf(t, update(classic(large), large)); got != None {
		t.Errorf("two: %q", got)
	}
}

// Each object stream may be within its limits and all of them together not.
func TestObjectStreamsTooLargeTogether(t *testing.T) {
	t.Parallel()
	data := packed(sample(), "", nil)
	f := &file{r: bytes.NewReader(data), size: int64(len(data))}
	x, err := f.readXref()
	if err != nil {
		t.Fatal(err)
	}
	after := func(unpacked, items int64) (*objects, error) {
		o := &objects{file: &file{r: f.r, size: f.size}, x: x, unpacked: unpacked, items: items}
		return o, o.pack(13, nil)
	}
	one, err := after(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	unpacked, items := maxUnpacked-one.unpacked, maxEntries-one.items
	if _, err := after(unpacked, items); err != nil {
		t.Errorf("at the limits: %v", err)
	}
	if _, err := after(unpacked+1, 0); err == nil {
		t.Error("a byte too many is accepted")
	}
	if _, err := after(0, items+1); err == nil {
		t.Error("an object too many is accepted")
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
