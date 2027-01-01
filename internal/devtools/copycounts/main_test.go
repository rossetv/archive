//go:build dev

package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/samepaper"
	"github.com/rossetv/archive/internal/stamps"
)

const guarantee = "Guarantee certificate for the kitchen window fitted at the house on Linden Row. " +
	"The frame and the glazing are covered against leaks, fogging and warping for ten years from 12 March 2024. " +
	"Order 55218, total paid 1480.00, installer Harbour Glass, reference QX7731. " +
	"Keep this certificate with your receipt and show both to the installer when you ask for a repair."

const boiler = "Annual service report for the gas boiler at the cottage in Alder Lane, visited by Northfield Heating. " +
	"The burner was cleaned, the seals replaced and the flue tested without any fault found. " +
	"Pressure showed 1.3 bar and the next visit is due before 2 October 2025, job number 90446."

// stampedPDF differs between two made on other days only in its stamps.
func stampedPDF(day string) []byte { return blankPDF(day, 0) }

// blankPDF is stampedPDF with pages that show no picture.
func blankPDF(day string, pages int) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Repeat("4 0 R ", pages), pages),
		"<< /Title (Windowpane) /CreationDate (D:202403" + day + "000000Z) >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var at []int
	for i, o := range objs {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Info 3 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// archive is an empty database as it was before there was any check, and its
// files. put stores a file and add a paper of one page.
func archive(t *testing.T) (dbPath, root string, put func([]byte) string, add func(id int, mime, sha, text string, trashed any)) {
	t.Helper()
	dir := t.TempDir()
	dbPath, root = filepath.Join(dir, "backup.db"), filepath.Join(dir, "data")
	store := files.New(root)
	put = func(data []byte) string {
		sha, _, err := store.Put(context.Background(), bytes.NewReader(data), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}
	d, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	exec := func(q string, args ...any) {
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE documents (id INTEGER PRIMARY KEY, title TEXT, filename TEXT, mime TEXT, sha256 TEXT, created_at INTEGER, trashed_at INTEGER)`)
	exec(`CREATE TABLE pages (document_id INTEGER, page INTEGER, text TEXT)`)
	add = func(id int, mime, sha, text string, trashed any) {
		exec(`INSERT INTO documents (id, title, filename, mime, sha256, created_at, trashed_at) VALUES (?, 'Windowpane', 'windowpane.pdf', ?, ?, ?, ?)`, id, mime, sha, id, trashed)
		exec(`INSERT INTO pages VALUES (?, 1, ?)`, id, text)
	}
	return dbPath, root, put, add
}

// backup is a few papers, and every hash their real files have.
func backup(t *testing.T) (dbPath, root string, hashes []string) {
	t.Helper()
	dbPath, root, put, add := archive(t)
	file := func(data []byte) string {
		sha := put(data)
		hashes = append(hashes, sha)
		sum, err := stamps.Hash(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if sum != stamps.None {
			hashes = append(hashes, strings.TrimPrefix(sum, stamps.None))
		}
		return sha
	}
	add(1, "application/pdf", file(stampedPDF("01")), guarantee, nil)
	add(2, "application/pdf", file(stampedPDF("02")), guarantee, nil)
	add(3, "image/jpeg", file([]byte("a photo")), boiler+" Kitchen window glazing covered against leaks.", nil)
	add(4, "application/pdf", strings.Repeat("ab", 32), "", nil) // its file is missing
	add(5, "application/pdf", file(stampedPDF("05")), guarantee, 1)
	add(6, "image/jpeg", file([]byte("another photo")), strings.Replace(guarantee, "March", "April", 1), nil)
	return dbPath, root, hashes
}

// hashLike is any hash, or enough of one to tell a file by.
var hashLike = regexp.MustCompile(`[0-9a-f]{16}`)

// secrets fails the test if the output holds a word of the papers, or a hash.
func secrets(t *testing.T, output string) {
	t.Helper()
	said := strings.ToLower(output)
	words := strings.FieldsFunc(strings.ToLower(guarantee+" "+boiler+" windowpane"), func(r rune) bool { return r < 'a' || r > 'z' })
	// The words the report itself is made of.
	ours := map[string]bool{"a": true, "and": true, "the": true, "for": true, "number": true, "without": true,
		"ask": true, "before": true, "both": true, "from": true, "is": true,
		"keep": true, "was": true}
	for _, w := range words {
		if !ours[w] && strings.Contains(" "+strings.ReplaceAll(said, "\n", " ")+" ", " "+w+" ") {
			t.Errorf("the output says %q:\n%s", w, output)
		}
	}
	if strings.Contains(said, stamps.None) || hashLike.MatchString(said) {
		t.Errorf("the output holds a hash:\n%s", output)
	}
}

func TestItReportsIdsAndNumbersAndChangesNothing(t *testing.T) {
	t.Parallel()
	dbPath, root, hashes := backup(t)
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dbPath, 0o400); err != nil {
		t.Fatal(err)
	}

	var out, errs bytes.Buffer
	if code := run([]string{"-db", dbPath, "-files", root}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	for _, want := range []string{
		"papers: 5\n", "pdfs: 3\n", "same: 1/2 runs 1.000 numbers 1.000 differing digits 0\n",
		"refused: 1/6 runs 0.", "refused: 2/6 runs 0.", "near pairs: 3\n",
		"equal second hash: 1/2\n", "pdfs without a second hash: 1\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
	secrets(t, out.String()+errs.String())
	for _, hash := range hashes {
		if strings.Contains(out.String()+errs.String(), hash) {
			t.Errorf("the output holds the hash of a file:\n%s", out.String())
		}
	}

	after, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beside, err := filepath.Glob(dbPath + "*")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || info.Mode().Perm() != 0o400 || len(beside) != 1 {
		t.Errorf("the database changed: mode %v, files %d", info.Mode().Perm(), len(beside))
	}
}

// madeUp gives n words, each chosen so that the run it ends has a hash below
// most: a print keeps the smallest hashes, so it can be made to see these.
func madeUp(words []string, n int, most uint64, next *int) []string {
	for range n {
		for {
			*next++
			w := "x"
			for v := *next; v > 0; v /= 26 {
				w += string(rune('a' + v%26))
			}
			h := fnv.New64a()
			_, _ = h.Write([]byte(strings.Join(append(words[max(0, len(words)-2):], w), " ")))
			if len(words) < 2 || h.Sum64() < most {
				words = append(words, w)
				break
			}
		}
	}
	return words
}

func TestAPairTheCheckWouldNotAskAboutIsNotListed(t *testing.T) {
	t.Parallel()
	next := 0
	common := madeUp(nil, 450, math.MaxUint64, &next)
	short := strings.Join(common, " ") + " 4471"
	long := strings.Join(madeUp(common, 100, math.MaxUint64/50, &next), " ") + " 4471"

	a, ok := samepaper.PrintOf([]string{short})
	b, okToo := samepaper.PrintOf([]string{long})
	if same, _ := samepaper.Same([]string{long}, []string{short}); !ok || !okToo || !same || samepaper.Near(b, a) {
		t.Fatal("the two texts are no longer alike and yet not near")
	}

	dbPath, root, _, add := archive(t)
	add(1, "image/jpeg", "", short, nil)
	add(2, "image/jpeg", "", long, nil)
	var out, errs bytes.Buffer
	if code := run([]string{"-db", dbPath, "-files", root}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if said := out.String(); strings.Contains(said, "same:") || strings.Contains(said, "refused:") || !strings.Contains(said, "near pairs: 0\n") {
		t.Errorf("a pair that is not near is listed:\n%s", said)
	}
}

func TestAnErrorQuotesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	broken := filepath.Join(dir, "windowpane.db")
	if err := os.WriteFile(broken, []byte(strings.Repeat(guarantee, 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{broken, filepath.Join(dir, "missing.db")} {
		var out, errs bytes.Buffer
		if code := run([]string{"-db", path, "-files", dir}, &out, &errs); code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
		secrets(t, out.String()+errs.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); err == nil {
		t.Error("a missing database was made")
	}
}

// photo is a picture of 620 by 877 pixels, 75 to the inch of an A4 sheet; each
// shade is another file.
func photo(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 620, 877))
	img.Pix[0] = shade
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// answeredPairs is a backup with one answered pair for each thing the replay
// tells apart. Pair n is of the papers 2n-1, the older, and 2n.
func answeredPairs(t *testing.T) (dbPath, root string) {
	t.Helper()
	dbPath, root, put, add := archive(t)
	d, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE documents ADD COLUMN held INTEGER NOT NULL DEFAULT 0`)
	exec(`CREATE TABLE copy_pairs (id INTEGER PRIMARY KEY, old_id INTEGER, new_id INTEGER, state TEXT, look TEXT, answer TEXT, answered_at INTEGER, undo TEXT)`)
	exec(`CREATE TABLE unlocked_papers (document_id INTEGER, locked_sha TEXT)`)

	shade := uint8(0)
	picture := func(id int, text string) string {
		shade += 10
		sha := put(photo(t, shade))
		add(id, "image/jpeg", sha, text, nil)
		return sha
	}
	same := func(ids ...int) {
		for _, id := range ids {
			picture(id, guarantee)
		}
	}
	look := func(better string, dpi int) string {
		return fmt.Sprintf(`{"suggest":"","judged":true,"better":%q,"new":{"pages":1,"dpi":%d},"old":{"pages":1,"dpi":%d}}`, better, dpi, dpi)
	}
	pair := func(id int, answer, look string, undo any) {
		exec(`INSERT INTO copy_pairs VALUES (?, ?, ?, 'answered', NULLIF(?, ''), ?, ?, ?)`, id, 2*id-1, 2*id, look, answer, 2*id, undo)
	}

	picture(1, guarantee)
	dropped := picture(2, guarantee)
	exec(`UPDATE documents SET trashed_at = 3 WHERE id = 2`)
	pair(1, "old", look("old", 75), nil)

	same(3, 4)
	pair(2, "new", look("same", 75), nil)

	same(5, 6)
	pair(3, "new", look("same", 75), `{"docs":[{"doc":5,"before":{"held":true}},{"doc":6,"before":{"held":false}}]}`)

	same(7, 8)
	pair(4, "old", look("old", 300), nil)

	picture(9, guarantee)
	picture(10, strings.Replace(guarantee, "March", "April", 1))
	pair(5, "both", look("old", 75), nil)

	same(11)
	add(12, "image/jpeg", dropped, guarantee, 3)
	pair(6, "old", look("old", 75), nil)

	add(13, "application/pdf", put(stampedPDF("01")), guarantee, 3)
	same(14)
	pair(7, "new", "", nil)

	same(15)
	add(16, "application/pdf", put(stampedPDF("02")), guarantee, 3)
	pair(8, "old", look("old", 75), nil)

	same(17)
	exec(`INSERT INTO unlocked_papers VALUES (2, ?)`, picture(18, guarantee))
	pair(9, "old", look("old", 75), nil)

	// Added while pair 1 still waited, so nothing would have refused it.
	same(19)
	add(20, "image/jpeg", dropped, guarantee, 3)
	exec(`UPDATE documents SET created_at = 1 WHERE id = 20`)
	pair(10, "old", look("old", 75), nil)

	same(21, 22)
	exec(`INSERT INTO copy_pairs (id, old_id, new_id, state) VALUES (11, 21, 22, 'open')`)
	// Its newer paper is gone for good.
	same(23)
	pair(12, "old", look("old", 75), nil)

	same(25)
	add(26, "application/pdf", strings.Repeat("ab", 32), guarantee, nil)
	pair(13, "old", look("old", 75), nil)
	return dbPath, root
}

func TestLaterPagesAreMeasuredWhereALookDoesNotTellOfThem(t *testing.T) {
	t.Parallel()
	dbPath, root, put, add := archive(t)
	d, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	add(1, "application/pdf", put(blankPDF("01", 2)), guarantee, nil)
	add(2, "application/pdf", put(blankPDF("02", 2)), guarantee, nil)
	const look = `{"judged":true,"certain":true,"whole":true,"better":"new","new":{"pages":2,"typed":true},"old":{"pages":2,"typed":true}}`
	for _, q := range []string{
		`ALTER TABLE documents ADD COLUMN held INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE unlocked_papers (document_id INTEGER, locked_sha TEXT)`,
		`CREATE TABLE copy_pairs (id INTEGER PRIMARY KEY, old_id INTEGER, new_id INTEGER, state TEXT, look TEXT, answer TEXT, answered_at INTEGER, undo TEXT)`,
		`INSERT INTO copy_pairs VALUES (1, 1, 2, 'answered', '` + look + `', 'new', 3, NULL)`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	looks := filepath.Join(t.TempDir(), "looks.json")
	if err := os.WriteFile(looks, []byte(`{"1":`+look+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, more := range map[string][]string{"stored": nil, "from a file": {"-looks", looks}} {
		got := replayed(t, append([]string{"-db", dbPath, "-files", root, "-choices"}, more...)...)
		if !strings.Contains(got, "pair 1 answered new: would keep new\n") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

func replayed(t *testing.T, args ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	if code := run(args, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	secrets(t, out.String()+errs.String())
	return out.String()
}

func TestTheAnsweredPairsAreReplayed(t *testing.T) {
	t.Parallel()
	dbPath, root := answeredPairs(t)
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	want := `the stored looks do not say whether the AI is certain: taken as yes
pair 1 answered old: would keep old
pair 2 answered new: would keep old
pair 3 answered new: would keep new
pair 4 answered old: would ask, the resolution now measured differs from the stored one
pair 5 answered both: would ask, the texts differ
pair 6 answered old: refused, that file was dropped before
pair 7 answered new: would ask, there is no look
pair 8 answered old: refused, that file was dropped before
pair 9 answered old: refused, that file was dropped before
pair 10 answered old: would keep old
pair 13 answered old: would ask, a file cannot be measured
answered pairs: 11
refused: 3
kept as answered: 3
kept otherwise: 1
asked: 4
`
	if got := replayed(t, "-db", dbPath, "-files", root, "-choices"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if after, err := os.ReadFile(dbPath); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the database changed: %v", err)
	}
}

func TestLooksFromAFileReplaceTheStoredOnes(t *testing.T) {
	t.Parallel()
	dbPath, root := answeredPairs(t)
	looks := filepath.Join(t.TempDir(), "looks.json")
	const one = `"new":{"pages":1,"dpi":300,"pixels":877},"old":{"pages":1,"dpi":300,"pixels":877}`
	if err := os.WriteFile(looks, []byte(`{"1":{"judged":true,"better":"old",`+one+`},"4":{"judged":true,"certain":true,"whole":true,"better":"old",`+one+`},"10":{"judged":true,"certain":true,"better":"old",`+one+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := replayed(t, "-db", dbPath, "-files", root, "-choices", "-looks", looks)
	for _, want := range []string{
		"pair 1 answered old: would ask, the AI is not certain\n",
		"pair 2 answered new: would ask, there is no look\n",
		"pair 4 answered old: would keep old\n",
		"pair 10 answered old: would ask, the AI was not shown every page\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "stored looks") {
		t.Errorf("the output speaks of the stored looks:\n%s", got)
	}

	if err := os.WriteFile(looks, []byte(guarantee), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := run([]string{"-db", dbPath, "-files", root, "-choices", "-looks", looks}, &out, &errs); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	secrets(t, out.String()+errs.String())
}
