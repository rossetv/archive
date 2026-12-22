package web

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/rossetv/archive/web"
)

func staticTree() fstest.MapFS {
	return fstest.MapFS{
		"index.html":             {Data: []byte(`<link rel="stylesheet" href="/css/app.css"><link rel="modulepreload" href='/js/deep/page.js'>`)},
		"css/app.css":            {Data: []byte(`@import url(/css/deep/more.css);` + strings.Repeat("body{margin:0}", 100))},
		"css/deep/more.css":      {Data: []byte("p{}")},
		"js/deep/page.js":        {Data: []byte("const a = `/css/${n}.css`; const b = './near.js'; const c = '/api/me';")},
		"fonts/x.bin":            {Data: []byte{0, 1, 2}},
		"js/uses-new-folder.txt": {Data: []byte(`"/fonts/x.bin"`)},
	}
}

func staticServer(t *testing.T, tree fs.FS) http.Handler {
	t.Helper()
	f := newSweepFixture(t)
	return New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: noVerifier{}, Static: tree}, testRoutes())
}

func get(h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	return serve(h, r)
}

func prefixOf(t *testing.T, h http.Handler) string {
	t.Helper()
	m := regexp.MustCompile(`/s/[0-9a-f]+/`).FindString(get(h, "/").Body.String())
	if m == "" {
		t.Fatalf("no hashed reference in the shell: %s", get(h, "/").Body)
	}
	return m
}

func TestStaticAbsoluteReferencesPointAtTheHashedTree(t *testing.T) {
	t.Parallel()
	h := staticServer(t, staticTree())
	p := prefixOf(t, h)
	for path, want := range map[string][]string{
		"/":                          {`href="` + p + `css/app.css"`, `href='` + p + `js/deep/page.js'`},
		p + "css/app.css":            {"url(" + p + "css/deep/more.css)"},
		p + "js/deep/page.js":        {"`" + p + "css/${n}.css`", "'./near.js'", "'/api/me'"},
		p + "js/uses-new-folder.txt": {`"` + p + `fonts/x.bin"`},
		"/js/deep/page.js":           {"`" + p + "css/${n}.css`"},
		p + "css/deep/more.css":      {"p{}"},
	} {
		body := get(h, path).Body.String()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: want %q in %q", path, w, body)
			}
		}
	}
}

func TestStaticOnlyTheCurrentHashIsKeptForGood(t *testing.T) {
	t.Parallel()
	const (
		kept    = "public, max-age=31536000, immutable, no-transform"
		checked = "no-cache, no-transform"
	)
	h := staticServer(t, staticTree())
	p := prefixOf(t, h)
	for path, want := range map[string]string{
		p + "css/deep/more.css":    kept,
		"/s/0ld/css/deep/more.css": checked,
		"/css/deep/more.css":       checked,
		"/":                        checked,
		"/index.html":              checked,
		p + "index.html":           checked,
		"/documents/4":             checked,
	} {
		rec := get(h, path)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != want {
			t.Errorf("%s: %d %q, want 200 %q", path, rec.Code, rec.Header().Get("Cache-Control"), want)
		}
	}
	for _, path := range []string{"/js/gone.js", p + "js/gone.js", "/s/0ld/js/gone.js", p + "documents/4", p, "/s/0ld"} {
		rec := get(h, path)
		if rec.Code != 404 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q, want 404 \"no-store\"", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestStaticANewReleaseMovesTheHash(t *testing.T) {
	t.Parallel()
	changed := staticTree()
	changed["css/deep/more.css"] = &fstest.MapFile{Data: []byte("p{color:red}")}
	if a, b := prefixOf(t, staticServer(t, staticTree())), prefixOf(t, staticServer(t, changed)); a == b {
		t.Errorf("a changed file kept the prefix %s", a)
	}
}

func TestStaticRevalidatesPerEncoding(t *testing.T) {
	t.Parallel()
	h := staticServer(t, staticTree())
	plain := get(h, "/css/app.css")
	zipped := get(h, "/css/app.css", "Accept-Encoding", "br, gzip")
	if zipped.Header().Get("Content-Encoding") != "gzip" || !strings.HasPrefix(zipped.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("headers %v", zipped.Header())
	}
	if got := gunzip(t, zipped.Body); got != plain.Body.String() {
		t.Errorf("gzip body = %q", got)
	}
	if plain.Header().Get("Content-Encoding") != "" || get(h, "/css/app.css", "Accept-Encoding", "gzip;q=0").Header().Get("Content-Encoding") != "" {
		t.Error("gzip sent to a client that did not ask for it")
	}
	pe, ze := plain.Header().Get("ETag"), zipped.Header().Get("ETag")
	if pe == "" || ze == "" || pe == ze || zipped.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("etags %q %q vary %q", pe, ze, zipped.Header().Get("Vary"))
	}
	if got := get(h, "/css/app.css", "Accept-Encoding", "gzip", "If-None-Match", ze).Code; got != 304 {
		t.Errorf("same gzip ETag: %d, want 304", got)
	}
	if got := get(h, "/css/app.css", "If-None-Match", ze).Code; got != 200 {
		t.Errorf("gzip ETag without gzip: %d, want 200", got)
	}
}

func TestStaticBootPreloadsWhatEachPageImports(t *testing.T) {
	t.Parallel()
	tree, err := fs.Sub(web.Static, "static")
	if err != nil {
		t.Fatal(err)
	}
	h := staticServer(t, tree)
	m := regexp.MustCompile(`const NEEDS = (\{.*\});`).FindStringSubmatch(get(h, "/js/boot.js").Body.String())
	if m == nil {
		t.Fatal("boot.js has no list of modules")
	}
	needs := map[string][]string{}
	if err := json.Unmarshal([]byte(m[1]), &needs); err != nil {
		t.Fatal(err)
	}

	read := func(name string) string {
		b, err := fs.ReadFile(tree, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	imports := func(module string) (found []string) {
		for _, m := range regexp.MustCompile(`(?:\bfrom|(?m:^import)) '(\.[^']+)\.js'`).FindAllStringSubmatch(read("js/"+module+".js"), -1) {
			found = append(found, path.Join(path.Dir(module), m[1]))
		}
		return found
	}

	first := map[string]bool{}
	for _, m := range regexp.MustCompile(`modulepreload" href="/s/\w+/js/([^"]+)\.js"`).FindAllStringSubmatch(get(h, "/").Body.String(), -1) {
		first[m[1]] = true
	}
	var walk func(module string, seen map[string]bool)
	walk = func(module string, seen map[string]bool) {
		for _, dep := range imports(module) {
			if !seen[dep] {
				seen[dep] = true
				walk(dep, seen)
			}
		}
	}
	core := map[string]bool{}
	walk("main", core)
	if !maps.Equal(first, core) {
		t.Errorf("index.html preloads %v, main.js imports %v", slices.Sorted(maps.Keys(first)), slices.Sorted(maps.Keys(core)))
	}

	var pages []string
	for _, m := range regexp.MustCompile(`register\('([a-z]+)`).FindAllStringSubmatch(read("js/main.js"), -1) {
		pages = append(pages, m[1])
	}
	for _, m := range regexp.MustCompile(`import\('\./(settings/\w+)\.js'\)`).FindAllStringSubmatch(read("js/settings.js"), -1) {
		pages = append(pages, m[1])
	}
	for _, page := range pages {
		listed := needs[page]
		if len(listed) == 0 {
			t.Errorf("%s: nothing preloaded", page)
		}
		have := maps.Clone(core)
		if strings.HasPrefix(page, "settings/") {
			walk("settings", have)
			have["settings"] = true
		}
		for _, name := range listed {
			have[name] = true
		}
		for _, name := range listed {
			for _, dep := range imports(name) {
				if !have[dep] {
					t.Errorf("%s: %s imports %s, which is not preloaded", page, name, dep)
				}
			}
		}
	}
}

func gunzip(t *testing.T, r io.Reader) string {
	t.Helper()
	z, err := gzip.NewReader(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
