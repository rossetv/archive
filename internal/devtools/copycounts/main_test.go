//go:build dev

package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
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
func stampedPDF(day string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [] /Count 0 >>",
		"<< /Title (Windowpane) /CreationDate (D:202403" + day + "000000Z) >>",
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
		exec(`INSERT INTO documents VALUES (?, 'Windowpane', 'windowpane.pdf', ?, ?, ?, ?)`, id, mime, sha, id, trashed)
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
	ours := map[string]bool{"a": true, "and": true, "the": true, "for": true, "number": true, "without": true}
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
