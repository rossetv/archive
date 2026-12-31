package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// docsMaxJSON caps a JSON request body.
const docsMaxJSON = 1 << 20

// DocsStepUp spends a step-up grant; *passkey.Service is the real one.
type DocsStepUp interface {
	ConsumeStepUp(ctx context.Context, token, nonce string, userID int64, action string) error
}

// DocsRerunner starts a document over: what is "text" (read the pages again, then
// classify) or "classify". It returns store.ErrNotFound for a document the
// principal cannot see and store.ErrInvalid for one that cannot be rerun now.
type DocsRerunner interface {
	Rerun(ctx context.Context, p authz.Principal, id int64, what string) error
}

// DocsHeldMail is the mail a person with manage_settings has to decide on;
// *mail.Service is the real one.
type DocsHeldMail interface {
	ListHeld(ctx context.Context) ([]mail.Held, error)
	AcceptHeld(ctx context.Context, id, userID int64) (n int, kept bool, err error)
	AllowHeld(ctx context.Context, id, userID int64) (mail.Allowed, error)
	DropHeld(ctx context.Context, id, by int64) error
	UndropHeld(ctx context.Context, id int64) error
	HeldFiles(ctx context.Context, id int64) ([]mail.HeldFile, error)
	HeldAttachment(ctx context.Context, id int64, n int) ([]byte, error)
	HeldText(ctx context.Context, id int64) (text string, cut bool, err error)
}

// Docs serves the library, document, unlock, bulk, upload, values, activity and
// Trash routes.
type Docs struct {
	Store    *store.Store
	DB       *db.DB
	Files    *files.Store
	PDF      *pdf.Engine
	Heavy    imaging.Heavy
	Ingest   *ingest.Service
	Taxonomy *taxonomy.Service
	// Attributes changes the attributes themselves.
	Attributes *attrchange.Service
	// Reprocess is read for the rows of its runs; nil means none are listed.
	Reprocess *reprocess.Service
	StepUp    DocsStepUp
	Rerun     DocsRerunner
	// SecLog may be nil; Trash emptied and held mail decisions are then not recorded.
	SecLog *seclog.Log
	// Mail may be nil; the Activity screen then shows no held mail.
	Mail DocsHeldMail
	// Unlock may be nil; no locked PDF can then be given its password.
	Unlock Unlocker
	// Meaning may be nil; search by meaning is then off.
	Meaning DocsMeaning
	// Warnings lists the health warnings to show the caller; may be nil.
	Warnings func(ctx context.Context, p authz.Principal) []api.HealthPart
	// Clearer adds to questions the clearer words offered for their rules; may be nil.
	Clearer func(ctx context.Context, p authz.Principal, doubts []api.Doubt)
}

// Areas returns the registration of every area Docs serves; the caller adds
// the session, auth and settings areas.
func (d *Docs) Areas() Areas {
	return Areas{Library: d.library, Document: d.document, Bulk: d.bulk, Upload: d.upload, Values: d.values, Activity: d.activity, Trash: d.trash}
}

// audit records an action of the caller in the security log.
func (d *Docs) audit(r *http.Request, kind string, detail map[string]any) {
	if d.SecLog == nil {
		return
	}
	uid := docsPrincipal(r).UserID
	if err := d.SecLog.Write(context.WithoutCancel(r.Context()), kind, &uid, ClientIP(r.Context()), detail); err != nil {
		slog.Error("web: write security log", "err", err)
	}
}

func docsPrincipal(r *http.Request) authz.Principal {
	p, _ := PrincipalFrom(r.Context())
	return p
}

// pathID reads a positive numeric path value; ok is false for anything else.
func docsID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}

// decode reads a JSON body into v, refusing unknown fields and big bodies.
func docsDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, docsMaxJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			Error(w, http.StatusRequestEntityTooLarge, "request too large")
		} else if strings.HasSuffix(err.Error(), `unknown field "person"`) {
			Error(w, http.StatusBadRequest, "person is no longer accepted: send people, add_people or remove_people")
		} else {
			Error(w, http.StatusBadRequest, "invalid request body")
		}
		return false
	}
	// Setting the whole set drops people: the page has to say which ones it showed.
	if p, ok := v.(*api.PatchRequest); ok && p.People != nil && (p.Seen == nil || p.Seen.People == nil) {
		Error(w, http.StatusBadRequest, "send seen.people with people")
		return false
	}
	return true
}

// fail answers for err, adding the errors of ingest, taxonomy and mail to the
// store errors Fail knows.
func docsFail(w http.ResponseWriter, err error) {
	var worded interface{ Text() string }
	switch {
	case errors.Is(err, ingest.ErrForbidden), errors.Is(err, taxonomy.ErrForbidden):
		Error(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, ingest.ErrUnsupported):
		Error(w, http.StatusUnsupportedMediaType, "only PDF, JPEG, PNG and HEIC files are accepted")
	case errors.Is(err, ingest.ErrTooLarge):
		Error(w, http.StatusRequestEntityTooLarge, "file is too large")
	case errors.Is(err, ingest.ErrNoSpace):
		Error(w, http.StatusInsufficientStorage, docsDiskFull)
	case errors.Is(err, taxonomy.ErrBadName), errors.Is(err, taxonomy.ErrBadKind):
		Error(w, http.StatusBadRequest, "invalid request")
	case errors.Is(err, mail.ErrNotFound):
		Error(w, http.StatusNotFound, "not found")
	case errors.Is(err, mail.ErrFiling):
		Error(w, http.StatusConflict, "this mail is already being filed, so nothing was changed")
	case errors.Is(err, mail.ErrInfected):
		Error(w, http.StatusBadRequest, "this mail holds a virus, so it can only be discarded")
	case errors.Is(err, mail.ErrCannotAllow):
		Error(w, http.StatusBadRequest, "this sender cannot be allowed; the mail can be filed once")
	case errors.Is(err, mail.ErrNoUser):
		Error(w, http.StatusBadRequest, "choose a user who can sign in")
	case errors.Is(err, store.ErrInvalid) && errors.As(err, &worded):
		Error(w, http.StatusBadRequest, worded.Text())
	case errors.Is(err, store.ErrInvalid) && written(err) != "":
		Error(w, http.StatusBadRequest, written(err))
	default:
		Fail(w, err)
	}
}

// written is the sentence a refusal of the store carries for the reader, such as
// that an attribute is off, or "" where its words are only for a log.
func written(err error) string {
	msg, ok := strings.CutPrefix(err.Error(), store.ErrInvalid.Error()+": ")
	first, _ := utf8.DecodeRuneInString(msg)
	if !ok || first != '“' && !unicode.IsUpper(first) {
		return ""
	}
	return msg
}

// consumeStepUp spends the caller's grant for action; it answers 403 itself
// and returns false when there is none.
func (d *Docs) consumeStepUp(w http.ResponseWriter, r *http.Request, p authz.Principal, action string) bool {
	grant, nonce := StepupGrant(r)
	err := d.StepUp.ConsumeStepUp(r.Context(), grant, nonce, p.UserID, action)
	switch {
	case err == nil:
		return true
	case errors.Is(err, passkey.ErrGrant):
		Error(w, http.StatusForbidden, "confirm with your passkey first")
	default:
		docsFail(w, err)
	}
	return false
}
