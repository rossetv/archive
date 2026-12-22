//go:build dev

package main

import (
	"bytes"
	"fmt"
	"strings"
)

// latin1 makes a WinAnsi PDF string body.
func latin1(s string) []byte {
	var b []byte
	for _, r := range s {
		switch {
		case r == '\\' || r == '(' || r == ')':
			b = append(b, '\\', byte(r))
		case r < 256:
			b = append(b, byte(r))
		default:
			b = append(b, '?')
		}
	}
	return b
}

// buildPDF numbers the objects from 1; object 1 is the catalog.
func buildPDF(objs []string, trailer string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := []int{}
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailer, x)
	return b.Bytes()
}

func stream(dict string, data []byte) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

func pageContent(lines []string) []byte {
	var body bytes.Buffer
	body.WriteString("BT /F1 12 Tf 56 780 Td 18 TL ")
	for i, l := range lines {
		if i == 0 {
			body.WriteString("/F1 20 Tf ")
		}
		fmt.Fprintf(&body, "(%s) Tj T* ", latin1(l))
		if i == 0 {
			body.WriteString("/F1 12 Tf ")
		}
	}
	body.WriteString("ET")
	return body.Bytes()
}

// pagesPDF is a born-digital PDF with a text layer. enc, when set, encrypts each stream.
func pagesPDF(pages [][]string, enc func(obj int, b []byte) []byte, trailer string, extra ...string) []byte {
	kids := []string{}
	for i := range pages {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
	}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"}
	for i, lines := range pages {
		c := pageContent(lines)
		if enc != nil {
			c = enc(5+2*i, c)
		}
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 5+2*i),
			stream("", c))
	}
	return buildPDF(append(objs, extra...), trailer)
}
