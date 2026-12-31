package web

import (
	"context"
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// Unlocker takes the password off locked PDFs and keeps each person's passwords.
// It answers store.ErrNotFound for whatever the principal may not see, another
// person's try and password included.
type Unlocker interface {
	Try(ctx context.Context, p authz.Principal, id int64, password string) (api.UnlockResponse, error)
	Outcome(ctx context.Context, p authz.Principal, try string) (api.UnlockResponse, error)
	Passwords(ctx context.Context, p authz.Principal) ([]api.PDFPassword, error)
	Forget(ctx context.Context, p authz.Principal, id int64) error
}

// maxPDFPassword is the longest password, in bytes, that is tried.
const maxPDFPassword = 1000

func (d *Docs) unlock(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Unlock == nil {
		docsNotFound(w)
		return
	}
	var req api.UnlockRequest
	if !docsDecode(w, r, &req) {
		return
	}
	if len(req.Password) > maxPDFPassword {
		Error(w, http.StatusBadRequest, "That password is too long")
		return
	}
	out, err := d.Unlock.Try(r.Context(), docsPrincipal(r), id, req.Password)
	answerUnlock(w, out, err)
}

func (d *Docs) unlockOutcome(w http.ResponseWriter, r *http.Request) {
	if d.Unlock == nil {
		docsNotFound(w)
		return
	}
	out, err := d.Unlock.Outcome(r.Context(), docsPrincipal(r), r.PathValue("try"))
	answerUnlock(w, out, err)
}

func answerUnlock(w http.ResponseWriter, out api.UnlockResponse, err error) {
	if err != nil {
		docsFail(w, err)
		return
	}
	// The page counts the list, so it is never null.
	if out.Opened == nil {
		out.Opened = []int64{}
	}
	JSON(w, http.StatusOK, out)
}
