//go:build dev

package main

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec -- the PDF standard security handler
	"crypto/rand"
	"crypto/rc4" // #nosec
	"encoding/binary"
	"fmt"
	"image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const bigSample = "over-limit-101MB.pdf"

// drawSamples makes the sample files that are the same in every stand-in, which
// takes most of a start's time.
func drawSamples(ctx context.Context, r renderer, dir string) {
	must(os.MkdirAll(dir, 0o700))
	put := func(name string, b []byte) { must(os.WriteFile(filepath.Join(dir, name), b, 0o600)) }
	put("born-digital-1page.pdf", pagesPDF(makePaper(9030, 1).Pages, nil, ""))
	put("born-digital-12pages.pdf", pagesPDF(makePaper(9024, 12).Pages, nil, ""))
	put("scan-image-only.pdf", r.scanPDF(ctx, makePaper(9003, 2)))
	for _, s := range lockedSamples {
		put(s.file, lockedPDF(makePaper(s.n, 1), s.password))
	}
	put("photo.jpg", toJPEG(r.scanImage(ctx, makePaper(9005, 1), 1, true)))
	var b bytes.Buffer
	must(png.Encode(&b, r.scanImage(ctx, makePaper(9006, 1), 1, false)))
	put("screenshot.png", b.Bytes())
	put("notes-refused.txt", []byte(makePaper(9008, 1).text(1)+"\n"))
	if _, err := exec.LookPath("sips"); err != nil {
		log.Print("no HEIC sample: ", err)
		return
	}
	heicSrc := filepath.Join(dir, ".heic-src.jpg")
	must(os.WriteFile(heicSrc, toJPEG(r.scanImage(ctx, makePaper(9007, 1), 1, true)), 0o600))
	if out, err := exec.CommandContext(ctx, "sips", "-s", "format", "heic", heicSrc, "--out", filepath.Join(dir, "phone-photo.heic")).CombinedOutput(); err != nil {
		log.Printf("no HEIC sample: %v %s", err, out)
	}
	_ = os.Remove(heicSrc)
}

// american is a paper that "Write in British English" has something to change in.
type american struct{ file, title, kind, tag, note string }

var americanPapers = []american{
	{"american-valuation.pdf", "Jewelry valuation", "Certificate", "insurance", "Ring and watch, valued for the home policy"},
	{"american-service.pdf", "Car service", "Receipt", "car", "Check the tires by June"},
	{"american-gym.pdf", "Gym contract", "Contract", "Fitness center", ""},
	{"american-paint.pdf", "Paint color order", "Invoice", "home", ""},
}

func (a american) filing() map[string]any {
	f := paper{Title: a.title, Date: "2026-03-14", Sender: "Vandelay Services", Kind: a.kind, Tags: []string{a.tag}}.filing()
	f["note"] = a.note
	return f
}

// addAmerican sends the papers through the app's own pipeline; a.Run must be running.
func (l *library) addAmerican(ctx context.Context, alex int64) {
	add := l.adder(ctx, alex)
	for _, a := range americanPapers {
		add(pagesPDF([][]string{{"Vandelay Services", a.title, "14 March 2026", "", a.note}}, nil, ""), a.file, l.cols[0])
	}
	l.wait(ctx, 2*time.Minute)
}

// lockedPDF is p as a PDF that opens with password.
func lockedPDF(p paper, password string) []byte {
	enc, trailer, dict := lock(password, 4+2*len(p.Pages))
	return pagesPDF(p.Pages, enc, trailer, dict)
}

// lock is the standard security handler, revision 2: what encrypts a stream, and
// what a PDF says of it, the dictionary being object number encObj.
func lock(password string, encObj int) (enc func(obj int, b []byte) []byte, trailer, dict string) {
	pad := []byte("\x28\xbf\x4e\x5e\x4e\x75\x8a\x41\x64\x00\x4e\x56\xff\xfa\x01\x08\x2e\x2e\x00\xb6\xd0\x68\x3e\x80\x2f\x0c\xa9\xfe\x64\x53\x69\x7a")
	pw := func(s string) []byte { return append([]byte(s), pad...)[:32] }
	rc := func(key, in []byte) []byte {
		c, err := rc4.NewCipher(key)
		must(err)
		out := make([]byte, len(in))
		c.XORKeyStream(out, in)
		return out
	}
	h := func(parts ...[]byte) []byte { s := md5.Sum(bytes.Join(parts, nil)); return s[:] }
	perm := binary.LittleEndian.AppendUint32(nil, 0xfffffffc)
	id := h([]byte("standin"))
	// The owner's password opens the file too, so nobody is told it.
	o := rc(h(pw(rand.Text()))[:5], pw(password))
	key := h(pw(password), o, perm, id)[:5]
	enc = func(obj int, b []byte) []byte {
		return rc(h(key, []byte{byte(obj), byte(obj >> 8), byte(obj >> 16), 0, 0})[:10], b)
	}
	return enc, fmt.Sprintf("/Encrypt %d 0 R /ID [<%x><%x>]", encObj, id, id),
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /P -4 /O <%x> /U <%x> >>", o, rc(key, pad))
}

// bigPDF is a sparse file just over the upload limit.
func bigPDF(path string) {
	f, err := os.Create(path)
	must(err)
	_, err = f.WriteString("%PDF-1.4\n")
	must(err)
	must(f.Truncate(101 << 20))
	must(f.Close())
}
