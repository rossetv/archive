package web

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// hashedRoot is where the tree is served under a hash of its contents, so a
// browser can keep what it finds there until a release moves the hash.
const hashedRoot = "s/"

// The Cache-Control of the shell. no-transform stops a proxy rewriting a page,
// or adding a script the content security policy would then block.
const (
	recheck = "no-cache, no-transform"
	forGood = "public, max-age=31536000, immutable, no-transform"
)

// shellFiles is the web shell, read, rewritten and compressed once at start.
type shellFiles struct {
	version string
	files   map[string]shellFile
	dirs    []string // top-level folders, with their slash
}

type shellFile struct {
	contentType string
	plain, gz   []byte // gz is nil when compressing is not worth it
	etag        string // of plain, unquoted
}

// newShellFiles panics on an unreadable tree: it is embedded in the binary.
func newShellFiles(tree fs.FS) *shellFiles {
	t := &shellFiles{files: map[string]shellFile{}}
	var names []string
	must(fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(tree, name)
		t.files[name] = shellFile{plain: b}
		names = append(names, name)
		return err
	}))
	t.writeNeeds()

	// What may follow the slash of an absolute reference into the tree.
	var targets []string
	entries, err := fs.ReadDir(tree, ".")
	must(err)
	for _, e := range entries {
		switch {
		case e.IsDir():
			t.dirs = append(t.dirs, e.Name()+"/")
			targets = append(targets, regexp.QuoteMeta(e.Name()+"/"))
		case e.Name() != "index.html":
			targets = append(targets, regexp.QuoteMeta(e.Name())+"[\"'`)?#]")
		}
	}
	refs := regexp.MustCompile("([\"'`]|url\\()/(" + strings.Join(targets, "|") + ")")
	rewrite := func(b []byte, version string) []byte {
		if len(targets) == 0 {
			return b
		}
		return refs.ReplaceAll(b, []byte("${1}/"+hashedRoot+version+"/${2}"))
	}

	// Hashed as rewritten, so a change to the rewriting moves the hash too.
	sum := sha256.New()
	for _, name := range names {
		b := rewrite(t.files[name].plain, "")
		_, _ = fmt.Fprintf(sum, "%s %d\n", name, len(b))
		_, _ = sum.Write(b)
	}
	t.version = hex.EncodeToString(sum.Sum(nil))[:16]

	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	must(err)
	for _, name := range names {
		f := shellFile{plain: rewrite(t.files[name].plain, t.version)}
		f.contentType = mime.TypeByExtension(path.Ext(name))
		// Not every system knows YAML, and Safari adds .txt to a download sniffed as text.
		if path.Ext(name) == ".yaml" {
			f.contentType = "application/yaml"
		}
		if f.contentType == "" {
			f.contentType = http.DetectContentType(f.plain)
		}
		etag := sha256.Sum256(f.plain)
		f.etag = hex.EncodeToString(etag[:8])
		buf.Reset()
		zw.Reset(&buf)
		_, err = zw.Write(f.plain)
		must(err)
		must(zw.Close())
		if buf.Len() < len(f.plain)*9/10 {
			f.gz = bytes.Clone(buf.Bytes())
		}
		t.files[name] = f
	}
	return t
}

var (
	imported  = regexp.MustCompile(`(?m)^(?:import|export)\b[^;']*'(\.[^']+)'`)
	mainRoute = regexp.MustCompile(`register\('([a-z]+)[^']*', (?:\(\) => import\('\./([^']+\.js)'\)|(\w+)\))`)
	// A module that several routes of main.js share is named there once.
	mainLoader   = regexp.MustCompile(`(?m)^const (\w+) = \(\) => import\('\./([^']+\.js)'\)`)
	settingsPage = regexp.MustCompile(`(\w+): \(\) => import\('\./(settings/\w+\.js)'\)`)
)

// writeNeeds tells boot.js which modules each page loads beside the first ones,
// so that it can ask for them at once, not one level of imports after another.
// The pages are read from main.js and settings.js, the modules from the imports.
func (t *shellFiles) writeNeeds() {
	boot, ok := t.files["js/boot.js"]
	if !ok {
		return
	}
	closure := func(entry string, known map[string]bool) []string {
		var found []string
		for queue := []string{entry}; len(queue) > 0; queue = queue[1:] {
			name := queue[0]
			f, ok := t.files[name]
			if !ok || known[name] {
				continue
			}
			known[name] = true
			found = append(found, strings.TrimSuffix(strings.TrimPrefix(name, "js/"), ".js"))
			for _, m := range imported.FindAllSubmatch(f.plain, -1) {
				queue = append(queue, path.Join(path.Dir(name), string(m[1])))
			}
		}
		return found
	}
	needs := map[string][]string{}
	add := func(page, entry string, have ...string) {
		known := map[string]bool{}
		for _, h := range append(have, "js/main.js") {
			closure(h, known)
		}
		needs[page] = closure(entry, known)
	}
	main := t.files["js/main.js"].plain
	shared := map[string]string{}
	for _, m := range mainLoader.FindAllSubmatch(main, -1) {
		shared[string(m[1])] = string(m[2])
	}
	for _, m := range mainRoute.FindAllSubmatch(main, -1) {
		add(string(m[1]), "js/"+cmp.Or(string(m[2]), shared[string(m[3])]))
	}
	for _, m := range settingsPage.FindAllSubmatch(t.files["js/settings.js"].plain, -1) {
		add("settings/"+string(m[1]), "js/"+string(m[2]), "js/settings.js")
	}
	b, err := json.Marshal(needs)
	must(err)
	boot.plain = bytes.Replace(boot.plain, []byte("/*needs*/{}"), b, 1)
	t.files["js/boot.js"] = boot
}

func must(err error) {
	if err != nil {
		panic("web: shell files: " + err.Error())
	}
}

// ServeHTTP serves a shell file, or index.html for any other path so the
// browser's router can take it (/setup/{token}, /l/{token}, screens).
func (t *shellFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if rest, ok := strings.CutPrefix(name, hashedRoot); ok {
		version, file, _ := strings.Cut(rest, "/")
		// An old hash, from a tab opened before a release, gets the current
		// file but must not keep it under that name. index.html is never kept.
		cache := recheck
		if version == t.version && file != "index.html" {
			cache = forGood
		}
		t.send(w, r, file, cache)
		return
	}
	if _, ok := t.files[name]; !ok {
		for _, dir := range t.dirs {
			if strings.HasPrefix(name, dir) {
				notFound(w, r)
				return
			}
		}
		name = "index.html"
	}
	t.send(w, r, name, recheck)
}

func (t *shellFiles) send(w http.ResponseWriter, r *http.Request, name, cache string) {
	f, ok := t.files[name]
	if !ok {
		notFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", cache)
	h.Set("Content-Type", f.contentType)
	body, etag := f.plain, f.etag
	if f.gz != nil {
		h.Set("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			h.Set("Content-Encoding", "gzip")
			body, etag = f.gz, f.etag+"-gz"
		}
	}
	h.Set("ETag", `"`+etag+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

// notFound keeps a cache in between from remembering a file as missing.
func notFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}
