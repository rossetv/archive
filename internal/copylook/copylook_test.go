package copylook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/samepaper"
)

func TestSuggest(t *testing.T) {
	signed, stamped, written := api.CopySeen{Signed: true}, api.CopySeen{Stamped: true}, api.CopySeen{Written: true}
	var plain api.CopySeen
	for name, c := range map[string]struct {
		look api.CopyLook
		want string
	}{
		"different documents":                {api.CopyLook{Other: true, Better: "new"}, "both"},
		"a number really differs":            {api.CopyLook{Numbers: "real", Better: "new", New: signed}, "both"},
		"each has what the other lacks":      {api.CopyLook{Better: "new", New: signed, Old: stamped}, "both"},
		"only the new one is signed":         {api.CopyLook{Better: "old", New: signed}, "new"},
		"only the old one is signed":         {api.CopyLook{Better: "new", Old: signed}, "old"},
		"signed beats the other's writing":   {api.CopyLook{Better: "new", New: written, Old: api.CopySeen{Signed: true, Written: true}}, "old"},
		"a stamp on one only is not enough":  {api.CopyLook{Better: "new", New: plain, Old: stamped}, "new"},
		"a misread number leaves the better": {api.CopyLook{Numbers: "misread", Better: "new"}, "new"},
		"neither is better":                  {api.CopyLook{Better: "same"}, "old"},
		"a whole page beats a cut one":       {api.CopyLook{Better: "same", Old: api.CopySeen{Cut: "edge"}}, "new"},
		"both are cut":                       {api.CopyLook{Better: "same", New: api.CopySeen{Cut: "edge"}, Old: api.CopySeen{Cut: "edge"}}, "old"},
		"a signature before a whole page":    {api.CopyLook{Better: "same", Old: api.CopySeen{Signed: true, Cut: "edge"}}, "old"},
		"a cut line is not something lacked": {api.CopyLook{Better: "new", New: api.CopySeen{Written: true, Cut: "last_line"}}, "new"},
	} {
		if got := suggest(c.look); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// paperSheet is a drawn page of 1240 by 1754 pixels, an A4 sheet at 150 dpi.
func paperSheet() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 1240, 1754))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	return img
}

// scrawl draws a signature across box, in fractions of the page, falling by
// slope of its width.
func scrawl(img *image.RGBA, box api.Box, c color.Color, slope float64) {
	w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	for i := range int(box.W * w) {
		x := int(box.X*w) + i
		y := int(box.Y*h+box.H*h/2*(1+0.8*math.Sin(float64(i)/9))) + int(slope*float64(i))
		draw.Draw(img, image.Rect(x, y-4, x+4, y+4), image.NewUniform(c), image.Point{}, draw.Src)
	}
}

func jpegOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func file(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "scan")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func photo(t *testing.T, img image.Image) Scan {
	t.Helper()
	return Scan{Path: file(t, jpegOf(t, img)), Kind: imaging.JPEG}
}

// scanned is a PDF of A4 pages, each filled by its picture; a nil picture is a
// typed page with a small logo.
func scanned(t *testing.T, pages ...image.Image) Scan {
	t.Helper()
	return pdfOf(t, 595, 842, pages...)
}

// pdfOf is a PDF as scanned, of pages w by h points.
func pdfOf(t *testing.T, w, h int, pages ...image.Image) Scan {
	t.Helper()
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	kids := ""
	stream := func(dict string, body []byte) string {
		return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(body), body)
	}
	for _, p := range pages {
		n := len(objs) + 1
		kids += fmt.Sprintf("%d 0 R ", n)
		content := "BT /F1 18 Tf 50 700 Td (A made-up typed page) Tj ET q 80 0 0 40 450 770 cm /Im Do Q"
		if p != nil {
			content = fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im Do Q", w, h)
		}
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> /XObject << /Im %d 0 R >> >> >>", w, h, n+1, n+2),
			stream("", []byte(content)))
		if p == nil {
			p = image.NewRGBA(image.Rect(0, 0, 160, 80))
		}
		b := p.Bounds()
		objs = append(objs, stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode", b.Dx(), b.Dy()), jpegOf(t, p)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, o := range objs {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return Scan{Path: file(t, out.Bytes())}
}

func looker(t *testing.T) Looker {
	t.Helper()
	heavy := imaging.NewHeavy()
	e := pdf.New(pdf.WithHeavy(heavy))
	t.Cleanup(func() { _ = e.Close() })
	return Looker{PDF: e, Heavy: heavy}
}

// fakeAI answers every request with status and body.
type fakeAI struct {
	ask      Ask
	calls    atomic.Int32
	request  atomic.Value // the last request's body
	pictures atomic.Int32 // in the last request
	limit    atomic.Int64 // the time the last request was given
}

func newAI(t *testing.T, status int, body string) *fakeAI {
	t.Helper()
	f := &fakeAI{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.calls.Add(1)
		f.request.Store(string(b))
		f.pictures.Store(int32(strings.Count(string(b), `"media_type":"image/jpeg"`)))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	client := ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(s.URL), ai.WithHTTPClient(&http.Client{
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if by, ok := r.Context().Deadline(); ok {
				f.limit.Store(int64(time.Until(by)))
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}))
	f.ask = func(_ context.Context, _ int, call func(*ai.Client, string) (ai.Usage, error)) error {
		_, err := call(client, "a-model")
		return err
	}
	return f
}

func (f *fakeAI) asked() string { s, _ := f.request.Load().(string); return s }

func reply(stop, text string) string {
	b, _ := json.Marshal(text)
	return `{"stop_reason":"` + stop + `","content":[{"type":"text","text":` + string(b) + `}],"usage":{"input_tokens":10,"output_tokens":5}}`
}

// said is an answer in which first and second are as given and the rest is
// unremarkable.
func said(first, second string, numbers, differences string) string {
	return reply("end_turn", `{"same_document":true,"first":`+first+`,"second":`+second+
		`,"sharper":"first","better":"first","numbers":[`+numbers+`],"differences":[`+differences+`]}`)
}

const (
	bare     = `{"signed":false,"stamped":false,"handwritten":false,"cut":"no"}`
	hasSign  = `{"signed":true,"stamped":false,"handwritten":false,"cut":"no"}`
	lineGone = `{"signed":false,"stamped":false,"handwritten":false,"cut":"last_line"}`
)

func diff(what, in string, page int, present api.Box, missingPage int, missing api.Box) string {
	p, _ := json.Marshal(present)
	m, _ := json.Marshal(missing)
	return fmt.Sprintf(`{"what":%q,"in":%q,"page_present":%d,"box_present":%s,"page_missing":%d,"box_missing":%s}`, what, in, page, p, missingPage, m)
}

var signAt = api.Box{X: 0.55, Y: 0.8, W: 0.3, H: 0.06}

func TestLookTellsWhatTheAISawAndWhatItMeasured(t *testing.T) {
	t.Parallel()
	signedPage := paperSheet()
	scrawl(signedPage, signAt, color.RGBA{20, 40, 200, 255}, 0)
	blank := paperSheet()
	// The empty signature line.
	draw.Draw(blank, image.Rect(680, 1500, 1055, 1503), image.Black, image.Point{}, draw.Src)
	f := newAI(t, 200, said(bare, hasSign, `"misread"`, diff("signature", "second", 1, signAt, 1, signAt)))
	digits := []samepaper.Digit{{A: "1,250.00", B: "1,260.00", PageA: 1, PageB: 1}}

	got, _, used, err := looker(t).Look(context.Background(), photo(t, blank), photo(t, signedPage), digits, f.ask)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Judged || got.Suggest != "old" || got.Better != "new" || got.Sharper != "new" || got.Numbers != "misread" || got.Other {
		t.Errorf("look = %+v", got)
	}
	if !got.Old.Signed || got.New.Signed {
		t.Errorf("signed: new %v, old %v", got.New.Signed, got.Old.Signed)
	}
	if got.New.DPI != 150 || got.New.Pages != 1 || got.New.Colour == nil || *got.New.Colour || got.Old.Colour == nil || !*got.Old.Colour {
		t.Errorf("measured: new %+v, old %+v", got.New, got.Old)
	}
	if len(got.Old.Marks) != 1 || len(got.New.Marks) != 1 {
		t.Errorf("marks: new %v, old %v", got.New.Marks, got.Old.Marks)
	}
	if used.InputTokens != 10 || f.calls.Load() != 1 || f.pictures.Load() != 2 || !strings.Contains(f.asked(), "1,260.00") {
		t.Errorf("usage %+v, %d calls, %d pictures", used, f.calls.Load(), f.pictures.Load())
	}
}

func TestAMarkIsKeptOnlyWhereThePictureBearsItOut(t *testing.T) {
	t.Parallel()
	blue := color.RGBA{20, 40, 200, 255}
	drawn := func(c color.Color, slope float64) image.Image {
		img := paperSheet()
		scrawl(img, signAt, c, slope)
		return img
	}
	faint := paperSheet()
	draw.Draw(faint, faint.Bounds(), image.NewUniform(color.Gray{232}), image.Point{}, draw.Src)
	scrawl(faint, signAt, color.Gray{185}, 0)
	elsewhere := api.Box{X: 0.1, Y: 0.1, W: 0.3, H: 0.06}
	skewed := api.Box{X: 0.55, Y: 0.8, W: 0.3, H: 0.1}
	for name, c := range map[string]struct {
		signed               image.Image
		other                image.Image
		present, missing     api.Box
		wantThere, wantEmpty int
	}{
		"both places right":              {drawn(blue, 0), paperSheet(), signAt, signAt, 1, 1},
		"a faint page":                   {faint, paperSheet(), signAt, signAt, 1, 1},
		"a skewed page":                  {drawn(blue, 0.1), paperSheet(), skewed, skewed, 1, 1},
		"nothing where it is said to be": {drawn(blue, 0), paperSheet(), elsewhere, signAt, 0, 0},
		"ink where it is said to miss":   {drawn(blue, 0), drawn(blue, 0), signAt, signAt, 1, 0},
		"a box off the page":             {drawn(blue, 0), paperSheet(), api.Box{X: 0.9, Y: 0.9, W: 0.3, H: 0.3}, signAt, 0, 0},
		"a wrong empty box leaves one":   {drawn(blue, 0), paperSheet(), signAt, api.Box{X: -1, Y: 0, W: 0.1, H: 0.1}, 1, 0},
		"a box as large as the page":     {drawn(blue, 0), paperSheet(), api.Box{W: 1, H: 1}, signAt, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAI(t, 200, said(hasSign, bare, "", diff("signature", "first", 1, c.present, 1, c.missing)))
			got, _, _, err := looker(t).Look(context.Background(), photo(t, c.signed), photo(t, c.other), nil, f.ask)
			if err != nil || !got.Judged {
				t.Fatal(got, err)
			}
			if len(got.New.Marks) != c.wantThere || len(got.Old.Marks) != c.wantEmpty {
				t.Errorf("marks: where it is %v, where it is missing %v", got.New.Marks, got.Old.Marks)
			}
		})
	}
}

func TestWhatOnlyOneScanHasIsKept(t *testing.T) {
	t.Parallel()
	l := looker(t)
	for name, c := range map[string]struct {
		first, second, differences string
		wantNew, wantOld           string
	}{
		"nothing":                       {hasSign, hasSign, "", "[]", "[]"},
		"a second signature":            {hasSign, hasSign, diff("signature", "second", 1, signAt, 1, signAt), "[]", "[signature]"},
		"a signature that is not boxed": {hasSign, bare, "", "[signature]", "[]"},
		"more on each": {lineGone, hasSign, diff("stamp", "first", 1, signAt, 1, signAt) + "," + diff("signature", "second", 1, signAt, 1, signAt),
			"[stamp]", "[signature last_line]"},
	} {
		f := newAI(t, 200, said(c.first, c.second, "", c.differences))
		got, _, _, err := l.Look(context.Background(), photo(t, paperSheet()), photo(t, paperSheet()), nil, f.ask)
		if err != nil || !got.Judged {
			t.Fatal(name, got, err)
		}
		if a, b := fmt.Sprint(got.New.Only), fmt.Sprint(got.Old.Only); a != c.wantNew || b != c.wantOld {
			t.Errorf("%s: only the new one has %s, only the old one %s", name, a, b)
		}
	}
}

func TestACutLastLineIsMarkedButNeverKeepsBoth(t *testing.T) {
	t.Parallel()
	line := api.Box{X: 0.1, Y: 0.93, W: 0.5, H: 0.03}
	whole := paperSheet()
	scrawl(whole, line, color.Black, 0)
	f := newAI(t, 200, said(bare, lineGone, "", diff("last_line", "first", 1, line, 1, line)))
	got, _, _, err := looker(t).Look(context.Background(), photo(t, whole), photo(t, paperSheet()), nil, f.ask)
	if err != nil {
		t.Fatal(err)
	}
	if got.Suggest != "new" || got.Old.Cut != "last_line" || len(got.New.Marks) != 1 || len(got.Old.Marks) != 1 {
		t.Errorf("look = %+v", got)
	}
}

func TestTheHigherResolutionCountsWhereTheAISeesNoDifference(t *testing.T) {
	t.Parallel()
	double := image.NewRGBA(image.Rect(0, 0, 2480, 3508))
	draw.Draw(double, double.Bounds(), image.White, image.Point{}, draw.Src)
	signed := `{"signed":true,"stamped":false,"handwritten":false,"cut":"no"}`
	for name, c := range map[string]struct {
		newer, older           string
		newSheet               image.Image
		photographed, wrapped  bool // the newer one
		wantSuggest, wantSharp string
	}{
		"twice as sharp":                 {bare, bare, double, false, false, "new", "new"},
		"about as sharp":                 {bare, bare, paperSheet(), false, false, "old", "same"},
		"sharper but cut":                {lineGone, bare, double, false, false, "old", "new"},
		"sharper but not the one signed": {bare, signed, double, false, false, "old", "new"},
		// Its resolution only assumes that it shows a whole sheet.
		"a photo of more pixels": {bare, bare, double, true, false, "old", "same"},
		"a photo in a PDF":       {bare, bare, double, false, true, "old", "same"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAI(t, 200, reply("end_turn", `{"same_document":true,"first":`+c.newer+`,"second":`+c.older+
				`,"sharper":"same","better":"same","numbers":[],"differences":[]}`))
			newer := scanned(t, c.newSheet)
			if c.photographed {
				newer = photo(t, c.newSheet)
			}
			if c.wrapped {
				// A photo put in a PDF, its page as many points as it has pixels.
				b := c.newSheet.Bounds()
				newer = pdfOf(t, b.Dx(), b.Dy(), c.newSheet)
			}
			got, _, _, err := looker(t).Look(context.Background(), newer, scanned(t, paperSheet()), nil, f.ask)
			if err != nil || got.Suggest != c.wantSuggest || got.Sharper != c.wantSharp {
				t.Errorf("suggests %q, sharper %q, %v", got.Suggest, got.Sharper, err)
			}
		})
	}
}

func TestACutLineIsNotMarkedWhereTheCutScanIsSuggested(t *testing.T) {
	t.Parallel()
	line := api.Box{X: 0.1, Y: 0.93, W: 0.5, H: 0.03}
	whole := paperSheet()
	scrawl(whole, line, color.Black, 0)
	signedPage := paperSheet()
	scrawl(signedPage, signAt, color.RGBA{20, 40, 200, 255}, 0)
	cutAndSigned := `{"signed":true,"stamped":false,"handwritten":false,"cut":"last_line"}`
	f := newAI(t, 200, said(bare, cutAndSigned, "", diff("signature", "second", 1, signAt, 1, signAt)+","+diff("last_line", "first", 1, line, 1, line)))
	got, _, _, err := looker(t).Look(context.Background(), photo(t, whole), photo(t, signedPage), nil, f.ask)
	if err != nil {
		t.Fatal(err)
	}
	if got.Suggest != "old" || len(got.New.Marks) != 1 || got.New.Marks[0].Box != signAt || len(got.Old.Marks) != 1 || got.Old.Marks[0].Box != signAt {
		t.Errorf("look = %+v", got)
	}
}

func TestWithoutTheAIOnlyWhatIsMeasuredIsTold(t *testing.T) {
	t.Parallel()
	l := looker(t)
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"down":                      {500, `{}`},
		"refused":                   {200, reply("refusal", "")},
		"empty":                     {200, reply("end_turn", "{}")},
		"nonsense":                  {200, reply("end_turn", "the second one")},
		"outside the schema":        {200, reply("schema_enforcement_failed", "")},
		"numbers nobody asked":      {200, said(bare, bare, `"real"`, "")},
		"a scan it says nothing of": {200, said(bare, "null", "", "")},
	} {
		f := newAI(t, c.status, c.body)
		got, _, _, err := l.Look(context.Background(), photo(t, paperSheet()), photo(t, paperSheet()), nil, f.ask)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Judged || got.Suggest != "" || got.Better != "" || got.Numbers != "" || got.New.DPI != 150 || got.Old.Pages != 1 || got.New.Colour == nil {
			t.Errorf("%s: %+v", name, got)
		}
		if f.calls.Load() != 1 {
			t.Errorf("%s: asked %d times", name, f.calls.Load())
		}
	}
	// No call can be made at all, as with no key set.
	none := func(context.Context, int, func(*ai.Client, string) (ai.Usage, error)) error {
		return errors.New("no key")
	}
	got, _, _, err := l.Look(context.Background(), photo(t, paperSheet()), photo(t, paperSheet()), nil, none)
	if err != nil || got.Judged || got.Suggest != "" {
		t.Errorf("no call: %+v, %v", got, err)
	}
	// Stopped while asking, the look is still to be made.
	ctx, cancel := context.WithCancel(context.Background())
	stop := func(context.Context, int, func(*ai.Client, string) (ai.Usage, error)) error {
		cancel()
		return ctx.Err()
	}
	if _, _, _, err := l.Look(ctx, photo(t, paperSheet()), photo(t, paperSheet()), nil, stop); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	// Stopped once the answer is in, it is paid for and kept.
	f := newAI(t, 200, said(bare, bare, "", ""))
	ctx, cancel = context.WithCancel(context.Background())
	late := func(c context.Context, n int, call func(*ai.Client, string) (ai.Usage, error)) error {
		defer cancel()
		return f.ask(c, n, call)
	}
	if got, _, _, err := l.Look(ctx, photo(t, paperSheet()), photo(t, paperSheet()), nil, late); err != nil || !got.Judged {
		t.Errorf("stopped after the answer: %+v, %v", got, err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTheTimeLimitIsOnTheCallAndNotOnTheWaitForIt(t *testing.T) {
	t.Parallel()
	page := photo(t, paperSheet())
	for name, c := range map[string]struct {
		refusals int // with a pause of 70 seconds, longer than the limit
		answers  bool
		suggest  string
	}{
		"a pause longer than the limit": {1, true, "old"},
		"a call that is never answered": {0, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				refusals := c.refusals
				client := ai.New(ai.Anthropic, "test-key-not-real", ai.WithHTTPClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
					status, body := 200, strings.Replace(said(bare, bare, "", ""), `\"better\":\"first\"`, `\"better\":\"second\"`, 1)
					switch {
					case refusals > 0:
						refusals--
						status, body = 429, "{}"
					case !c.answers:
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
					return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"70"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				})}))
				limiter := jobs.NewLimiter(1)
				ask := func(ctx context.Context, _ int, call func(*ai.Client, string) (ai.Usage, error)) error {
					return limiter.Do(ctx, "anthropic", func() error {
						_, err := call(client, "a-model")
						var refused *ai.Error
						if errors.As(err, &refused) && refused.Pause {
							return jobs.RateLimited(err, refused.RetryAfter)
						}
						return err
					})
				}
				got, _, _, err := Looker{Heavy: imaging.NewHeavy()}.Look(context.Background(), page, page, nil, ask)
				if err != nil || got.Suggest != c.suggest {
					t.Errorf("look = %+v, %v; want suggestion %q", got, err, c.suggest)
				}
			})
		})
	}
}

var pictureLine = regexp.MustCompile(`is page (\d+) of the (first|second) scan`)

func pagesSent(request string) (first, second []string) {
	for _, m := range pictureLine.FindAllStringSubmatch(request, -1) {
		if m[2] == "first" {
			first = append(first, m[1])
		} else {
			second = append(second, m[1])
		}
	}
	return first, second
}

func TestWhichPagesAreSent(t *testing.T) {
	t.Parallel()
	pages := func(n int, inked ...int) []image.Image {
		out := make([]image.Image, n)
		for i := range out {
			img := image.NewRGBA(image.Rect(0, 0, 124, 175))
			draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
			if slices.Contains(inked, i+1) {
				scrawl(img, api.Box{X: 0.2, Y: 0.4, W: 0.6, H: 0.2}, color.Black, 0)
			}
			out[i] = img
		}
		return out
	}
	digit := func(a, b int) []samepaper.Digit { return []samepaper.Digit{{A: "7", B: "1", PageA: a, PageB: b}} }
	// both is "[1 2 … n] [1 2 … n]".
	both := func(n int) string {
		var all []int
		for p := 1; p <= n; p++ {
			all = append(all, p)
		}
		return fmt.Sprint(all, " ", all)
	}
	for name, c := range map[string]struct {
		newer, older []image.Image
		digits       []samepaper.Digit
		want         string
		whole        bool
		limit        time.Duration
	}{
		"one page":                {pages(1), pages(1), nil, both(1), true, time.Minute},
		"four pages":              {pages(4), pages(4), nil, both(4), true, time.Minute},
		"six pages":               {pages(6), pages(6), nil, both(6), true, 80 * time.Second},
		"twenty pages":            {pages(20), pages(20), nil, both(20), true, 220 * time.Second},
		"twenty-one pages":        {pages(21, 7, 11), pages(21), nil, "[1 7 11 21] [1 7 11 21]", false, time.Minute},
		"six pages and a number":  {pages(6, 5), pages(6), digit(3, 3), "[1 3 5 6] [1 3 5 6]", false, time.Minute},
		"a page more":             {pages(6, 4), pages(5), nil, "[1 2 4 6] [1 2 4 5]", false, time.Minute},
		"two and three are short": {pages(2), pages(3), nil, "[1 2] [1 2 3]", true, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			numbers := strings.TrimSuffix(strings.Repeat(`"misread",`, len(c.digits)), ",")
			f := newAI(t, 200, said(bare, bare, numbers, ""))
			got, _, _, err := looker(t).Look(context.Background(), scanned(t, c.newer...), scanned(t, c.older...), c.digits, f.ask)
			if err != nil || !got.Judged {
				t.Fatal(got, err)
			}
			first, second := pagesSent(f.asked())
			if sent := fmt.Sprint(first, " ", second); sent != c.want || int(f.pictures.Load()) != len(first)+len(second) {
				t.Errorf("sent %s, %d pictures; want %s", sent, f.pictures.Load(), c.want)
			}
			if got.Whole != c.whole {
				t.Errorf("every page shown: %v", got.Whole)
			}
			if given := time.Duration(f.limit.Load()); given > c.limit || given < c.limit-8*time.Second {
				t.Errorf("given %v, want %v", given, c.limit)
			}
		})
	}
}

func TestANumberOnAPageNotShownIsNotTakenForAMisread(t *testing.T) {
	t.Parallel()
	var pages []image.Image
	var digits []samepaper.Digit
	for n := 1; n <= 6; n++ {
		pages = append(pages, nil)
		digits = append(digits, samepaper.Digit{A: "7", B: "1", PageA: n, PageB: n})
	}
	f := newAI(t, 200, said(bare, bare, `"misread","misread","misread","misread"`, ""))
	got, apart, _, err := looker(t).Look(context.Background(), scanned(t, pages...), scanned(t, pages...), digits, f.ask)
	if err != nil {
		t.Fatal(err)
	}
	if got.Numbers != "real" || got.Suggest != "both" || apart {
		t.Errorf("look = %+v", got)
	}
}

func TestOnlyACertainDifferenceTellsTwoPapersApart(t *testing.T) {
	t.Parallel()
	other := func(answer string) string {
		return strings.Replace(answer, `\"same_document\":true`, `\"same_document\":false`, 1)
	}
	digits := []samepaper.Digit{{A: "7", B: "1", PageA: 1, PageB: 1}, {A: "8", B: "2", PageA: 1, PageB: 1}}
	l := looker(t)
	for name, c := range map[string]struct {
		body    string
		apart   bool
		numbers string
	}{
		"a misprint":                   {said(bare, bare, `"misread","misread"`, ""), false, "misread"},
		"one number really differs":    {said(bare, bare, `"unsure","real"`, ""), true, "real"},
		"a number that cannot be told": {said(bare, bare, `"misread","unsure"`, ""), false, "real"},
		"another document":             {other(said(bare, bare, `"misread","misread"`, "")), true, "misread"},
		"an unusable answer":           {other(said(bare, bare, `"real","maybe"`, "")), false, ""},
	} {
		f := newAI(t, 200, c.body)
		got, apart, _, err := l.Look(context.Background(), photo(t, paperSheet()), photo(t, paperSheet()), digits, f.ask)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if apart != c.apart || got.Numbers != c.numbers {
			t.Errorf("%s: apart %v, numbers %q", name, apart, got.Numbers)
		}
	}
}

func TestDPIOfAScannedAndATypedPage(t *testing.T) {
	t.Parallel()
	f := newAI(t, 500, `{}`)
	got, _, _, err := looker(t).Look(context.Background(), scanned(t, paperSheet()), scanned(t, nil), nil, f.ask)
	if err != nil {
		t.Fatal(err)
	}
	if got.New.DPI != 150 || got.Old.DPI != 0 {
		t.Errorf("dpi = %d and %d, want 150 and 0", got.New.DPI, got.Old.DPI)
	}
}

func TestTwoPapersThatAreOnlyAlikeAreBothKept(t *testing.T) {
	t.Parallel()
	answer := strings.Replace(said(bare, bare, "", ""), `\"same_document\":true`, `\"same_document\":false`, 1)
	f := newAI(t, 200, answer)
	got, _, _, err := looker(t).Look(context.Background(), photo(t, paperSheet()), photo(t, paperSheet()), nil, f.ask)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Judged || !got.Other || got.Suggest != "both" {
		t.Errorf("look = %+v", got)
	}
	for _, compared := range []string{"who it is from", "who it is to", "about", "dates", "period", "reference numbers", "amounts", "hard to read"} {
		if !strings.Contains(f.asked(), compared) {
			t.Errorf("the question does not speak of %q", compared)
		}
	}
}
