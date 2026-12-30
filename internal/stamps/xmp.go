package stamps

import (
	"bytes"
	"regexp"
)

var xmpStamps = map[string]struct {
	kind  byte
	form  *regexp.Regexp
	limit int
}{
	"xmp:CreateDate":   {'c', xmpDate, maxDate},
	"xmp:ModifyDate":   {'m', xmpDate, maxDate},
	"xmp:MetadataDate": {'d', xmpDate, maxDate},
	"xmpMM:DocumentID": {'D', xmpID, maxID},
	"xmpMM:InstanceID": {'n', xmpID, maxID},
}

// xmpSpans reads the packet tag by tag, so that a title or a comment that only
// quotes a stamp's name is never masked. base is where data starts in the file.
func xmpSpans(data []byte, base int64) (spans []span, err error) {
	mask := func(name string, from, to int) error {
		s, ok := xmpStamps[name]
		if !ok {
			return nil
		}
		if to-from > s.limit || !s.form.Match(data[from:to]) {
			return errDoubt
		}
		spans = append(spans, stamp(s.kind, base+int64(from), int64(to-from)))
		return nil
	}
	i := 0
	// past moves i to just after the next end.
	past := func(end string) bool {
		n := bytes.Index(data[i:], []byte(end))
		if n < 0 {
			return false
		}
		i += n + len(end)
		return true
	}
	space := func() {
		for i < len(data) && isSpace(data[i]) {
			i++
		}
	}
	name := func() string {
		from := i
		for i < len(data) && !isSpace(data[i]) && data[i] != '=' && data[i] != '>' && data[i] != '/' && data[i] != '<' {
			i++
		}
		return string(data[from:i])
	}
	for past("<") {
		rest := data[i:]
		var end string
		switch {
		case bytes.HasPrefix(rest, []byte("!--")):
			end = "-->"
		case bytes.HasPrefix(rest, []byte("![CDATA[")):
			end = "]]>"
		case bytes.HasPrefix(rest, []byte("?")):
			end = "?>"
		case bytes.HasPrefix(rest, []byte("!")):
			return nil, errDoubt
		case bytes.HasPrefix(rest, []byte("/")):
			end = ">"
		}
		if end != "" {
			if !past(end) {
				return nil, errDoubt
			}
			continue
		}
		element := name()
		if element == "" {
			return nil, errDoubt
		}
		for {
			space()
			if i >= len(data) {
				return nil, errDoubt
			}
			if data[i] == '>' || data[i] == '/' {
				break
			}
			attribute := name()
			space()
			if attribute == "" || i >= len(data) || data[i] != '=' {
				return nil, errDoubt
			}
			i++
			space()
			if i >= len(data) || data[i] != '"' && data[i] != '\'' {
				return nil, errDoubt
			}
			quote := string(data[i])
			i++
			from := i
			if !past(quote) {
				return nil, errDoubt
			}
			if err := mask(attribute, from, i-1); err != nil {
				return nil, err
			}
		}
		if data[i] == '/' {
			if i+1 >= len(data) || data[i+1] != '>' {
				return nil, errDoubt
			}
			i += 2
			continue
		}
		i++
		if _, ok := xmpStamps[element]; !ok {
			continue
		}
		from := i
		if !past("<") || !bytes.HasPrefix(data[i:], []byte("/"+element+">")) {
			return nil, errDoubt
		}
		i--
		if err := mask(element, from, i); err != nil {
			return nil, err
		}
	}
	return spans, nil
}
