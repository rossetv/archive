package web

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/limits"
)

// uploadMaxFiles caps the files in one upload request.
const docsUploadMaxFiles = 50

// uploadMaxBody caps a whole upload request: every file at its largest, plus
// room for the form framing.
const docsUploadMaxBody = docsUploadMaxFiles*limits.MaxUploadBytes + 1<<20

func (d *Docs) upload(r *Registry) {
	r.Handle("POST", "/api/documents", authz.Upload, d.uploadDo)
}

// uploadDo streams each "files" part straight into ingest, so no file is held
// in memory. A file that is refused is reported in its own result and the rest
// carry on; only a broken request, or a file too big to skip past, ends it
// (the files after it are then missing from the results). Files past the
// cap are listed as not sent.
func (d *Docs) uploadDo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, docsUploadMaxBody)
	mr, err := r.MultipartReader()
	if err != nil {
		Error(w, http.StatusBadRequest, "expected a multipart form")
		return
	}
	p := docsPrincipal(r)
	out := api.UploadResponse{Results: []api.UploadResult{}}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			docsUploadFail(w, err)
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			_ = part.Close()
			continue
		}
		name := part.FileName()
		if len(out.Results) >= docsUploadMaxFiles {
			out.Results = append(out.Results, api.UploadResult{Name: name, Error: "Not sent: too many files in one upload"})
			continue
		}
		src := &sentFile{r: part}
		res, err := d.Ingest.Ingest(r.Context(), p, ingest.Input{Reader: src, Filename: name, Source: "upload"})
		if msg := docsUploadRefusal(err); msg != "" {
			out.Results = append(out.Results, api.UploadResult{Name: name, Error: msg})
			if errors.Is(err, ingest.ErrTooLarge) {
				break // the rest of this file is still on the wire; stop reading rather than drain it
			}
			continue
		}
		if src.err != nil {
			docsUploadFail(w, src.err)
			return
		}
		if err != nil {
			slog.Error("web: store an uploaded file", "err", err)
			status, failed := http.StatusInternalServerError, "Archive could not store the file"
			if errors.Is(err, ingest.ErrNoSpace) {
				status, failed = http.StatusInsufficientStorage, docsDiskFull
			}
			if len(out.Results) == 0 {
				Error(w, status, failed)
				return
			}
			// The files before it are stored, and the answer has to say so.
			out.Results = append(out.Results, api.UploadResult{Name: name, Error: failed})
			continue
		}
		out.Results = append(out.Results, api.UploadResult{Name: name, DocumentID: res.DocumentID, Duplicate: res.Duplicate, Dropped: res.Dropped})
	}
	if len(out.Results) == 0 {
		Error(w, http.StatusBadRequest, "no files in the upload")
		return
	}
	JSON(w, http.StatusOK, out)
}

const docsDiskFull = "Archive's disk is nearly full"

// docsAttachment is the Content-Disposition of a download. A name outside ASCII,
// or one a browser would decode (%xx, =?...?=), goes in filename*, with a plain
// filename beside it.
func docsAttachment(name string) string {
	plain := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '%' {
			return '_'
		}
		return r
	}, name)
	plain = strings.ReplaceAll(plain, "=?", "=_")
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": plain})
	if plain != name {
		// By hand: FormatMediaType writes filename* only for a name outside ASCII.
		disp += "; filename*=utf-8''" + strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
	}
	return disp
}

// sentFile keeps a failure to read what was sent, to tell it from one to store it.
type sentFile struct {
	r   io.Reader
	err error
}

func (f *sentFile) Read(b []byte) (int, error) {
	n, err := f.r.Read(b)
	if err != nil && err != io.EOF {
		f.err = err
	}
	return n, err
}

// docsUploadRefusal is the sentence for a file that was refused on its own
// account, or "" when the error is not about that one file.
func docsUploadRefusal(err error) string {
	switch {
	case errors.Is(err, ingest.ErrUnsupported):
		return "only PDF, JPEG, PNG and HEIC files are accepted"
	case errors.Is(err, ingest.ErrTooLarge):
		return "the file is too large"
	case errors.Is(err, ingest.ErrForbidden):
		return "you can't upload there"
	}
	return ""
}

// docsUploadFail answers for an upload that broke as a whole.
func docsUploadFail(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		Error(w, http.StatusRequestEntityTooLarge, "the upload is too large")
	case errors.Is(err, ingest.ErrForbidden):
		docsFail(w, err)
	default:
		Error(w, http.StatusBadRequest, "the upload could not be read")
	}
}
