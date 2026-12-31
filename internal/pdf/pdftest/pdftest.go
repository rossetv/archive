// Package pdftest makes PDFs for tests.
package pdftest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5" // #nosec G501 -- what the PDF format locks a file with
	"crypto/rc4" // #nosec G503 -- the same
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/limits"
)

// Cipher is how a PDF is locked.
type Cipher int

// The ciphers a PDF is locked with.
const (
	RC4    Cipher = iota // 128 bits, version 2 revision 3
	AES128               // version 4 revision 4
	AES256               // version 5 revision 6
)

// Locked is a PDF locked with password, by RC4 of 128 bits, with one line of
// text a page.
func Locked(password string, pages ...string) []byte {
	kids := ""
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	for i, text := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 5+2*i),
			Stream("", fmt.Sprintf("BT /F1 18 Tf 50 700 Td (%s) Tj ET", text)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	return Lock(RC4, password, objs)
}

// Unopenable is a locked PDF that password fits and no copy comes of: it has
// more pages than are taken.
func Unopenable(password string) []byte {
	return Locked(password, make([]string, limits.MaxPages+1)...)
}

// Stream is the body of a stream object.
func Stream(dict, body string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(body), body)
}

var literal = regexp.MustCompile(`\(([^()\\]*)\)`)

// Lock assembles a PDF from object bodies (object i+1 is objs[i], the first the
// catalog) and locks it. The strings of its dictionaries may hold no bracket or
// backslash.
func Lock(c Cipher, password string, objs []string) []byte {
	id := md5.Sum([]byte("pdftest")) // #nosec G401
	key, dict := standard(c, password, id[:])
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := make([]int, 0, len(objs)+1)
	object := func(body string) {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(offs), body)
	}
	for i, o := range objs {
		enc := func(plain string) []byte { return encrypt(c, key, i+1, []byte(plain)) }
		head, body, isStream := strings.Cut(o, "\nstream\n")
		head = literal.ReplaceAllStringFunc(head, func(s string) string { return fmt.Sprintf("<%x>", enc(s[1:len(s)-1])) })
		if isStream {
			sealed := enc(strings.TrimSuffix(body, "\nendstream"))
			head = regexp.MustCompile(`/Length \d+`).ReplaceAllString(head, fmt.Sprintf("/Length %d", len(sealed)))
			head += "\nstream\n" + string(sealed) + "\nendstream"
		}
		object(head)
	}
	object(dict)
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Encrypt %d 0 R /ID [<%x><%x>] >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, len(offs), id, id, x)
	return b.Bytes()
}

const perms = 0xfffffffc

// standard is the file's key and its encryption dictionary, by the standard
// security handler (ISO 32000-2, 7.6.4).
func standard(c Cipher, password string, id []byte) (key []byte, dict string) {
	const owner = "owner"
	p := binary.LittleEndian.AppendUint32(nil, perms)
	if c == AES256 {
		sum := sha256.Sum256([]byte("key of " + password))
		key = sum[:]
		entry := func(pw string, udata []byte) (hash, wrapped []byte) {
			valid, wrap := []byte("validsal"), []byte("wrapsalt")
			hash = slices.Concat(hardened(pw, valid, udata), valid, wrap)
			return hash, cbc(hardened(pw, wrap, udata), make([]byte, 16), key) // #nosec G407 -- the format fixes it
		}
		u, ue := entry(password, nil)
		o, oe := entry(owner, u)
		block := must(aes.NewCipher(key))
		sealed := make([]byte, 16)
		block.Encrypt(sealed, slices.Concat(p, []byte("\xff\xff\xff\xffTadb0000")))
		return key, fmt.Sprintf("<< /Filter /Standard /V 5 /R 6 /Length 256 /P -4 /O <%x> /U <%x> /OE <%x> /UE <%x> /Perms <%x> "+
			"/CF << /StdCF << /CFM /AESV3 /Length 32 >> >> /StmF /StdCF /StrF /StdCF >>", o, u, oe, ue, sealed)
	}
	o := turns(stretch(pad(owner)), pad(password))
	key = stretch(slices.Concat(pad(password), o, p, id))
	sum := md5.Sum(slices.Concat(pad(""), id)) // #nosec G401
	u := append(turns(key, sum[:]), make([]byte, 16)...)
	version := "/V 2 /R 3"
	if c == AES128 {
		version = "/V 4 /R 4 /CF << /StdCF << /CFM /AESV2 /Length 16 >> >> /StmF /StdCF /StrF /StdCF"
	}
	return key, fmt.Sprintf("<< /Filter /Standard %s /Length 128 /P -4 /O <%x> /U <%x> >>", version, o, u)
}

// pad is a password as revisions 3 and 4 take it: 32 bytes of Latin-1.
func pad(password string) []byte {
	var b []byte
	for _, r := range password {
		b = append(b, byte(r))
	}
	const filler = "\x28\xbf\x4e\x5e\x4e\x75\x8a\x41\x64\x00\x4e\x56\xff\xfa\x01\x08\x2e\x2e\x00\xb6\xd0\x68\x3e\x80\x2f\x0c\xa9\xfe\x64\x53\x69\x7a"
	return append(b, filler...)[:32]
}

func stretch(b []byte) []byte {
	sum := md5.Sum(b) // #nosec G401
	for range 50 {
		sum = md5.Sum(sum[:]) // #nosec G401
	}
	return sum[:]
}

// turns is RC4 twenty times, each with the key changed by the turn's number.
func turns(key, in []byte) []byte {
	out := slices.Clone(in)
	for i := range 20 {
		k := slices.Clone(key)
		for j := range k {
			k[j] ^= byte(i)
		}
		must(rc4.NewCipher(k)).XORKeyStream(out, out) // #nosec G405
	}
	return out
}

// hardened is the hash of revision 6.
func hardened(password string, salt, udata []byte) []byte {
	first := sha256.Sum256(slices.Concat([]byte(password), salt, udata))
	k := first[:]
	for round := 1; ; round++ {
		e := cbc(k[:16], k[16:32], bytes.Repeat(slices.Concat([]byte(password), k, udata), 64))
		sum := 0
		for _, v := range e[:16] {
			sum += int(v)
		}
		switch sum % 3 {
		case 0:
			h := sha256.Sum256(e)
			k = h[:]
		case 1:
			h := sha512.Sum384(e)
			k = h[:]
		default:
			h := sha512.Sum512(e)
			k = h[:]
		}
		if round >= 64 && int(e[len(e)-1]) <= round-32 {
			return k[:32]
		}
	}
}

// encrypt is a string or stream of object n, locked.
func encrypt(c Cipher, key []byte, n int, plain []byte) []byte {
	if c != AES256 {
		salt := ""
		if c == AES128 {
			salt = "sAlT"
		}
		sum := md5.Sum(slices.Concat(key, []byte{byte(n), byte(n >> 8), byte(n >> 16), 0, 0}, []byte(salt))) // #nosec G401
		key = sum[:]
	}
	if c == RC4 {
		out := make([]byte, len(plain))
		must(rc4.NewCipher(key)).XORKeyStream(out, plain) // #nosec G405
		return out
	}
	iv := []byte("made-up vector!!")
	fill := aes.BlockSize - len(plain)%aes.BlockSize
	return slices.Concat(iv, cbc(key, iv, slices.Concat(plain, bytes.Repeat([]byte{byte(fill)}, fill)))) // #nosec G407 -- a test file, the same each time
}

// cbc encrypts whole blocks.
func cbc(key, iv, plain []byte) []byte {
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(must(aes.NewCipher(key)), iv).CryptBlocks(out, plain)
	return out
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
