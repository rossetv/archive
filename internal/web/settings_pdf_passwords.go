package web

import (
	"net/http"

	"github.com/rossetv/archive/internal/api"
)

func (s *settingsAPI) myPDFPasswords(w http.ResponseWriter, r *http.Request) {
	if s.Unlock == nil {
		Error(w, http.StatusNotFound, "not found")
		return
	}
	me, _ := PrincipalFrom(r.Context())
	list, err := s.Unlock.Passwords(r.Context(), me)
	if err != nil {
		settingsFail(w, err)
		return
	}
	if list == nil {
		list = []api.PDFPassword{}
	}
	JSON(w, http.StatusOK, api.PDFPasswordsResponse{Passwords: list})
}

func (s *settingsAPI) forgetPDFPassword(w http.ResponseWriter, r *http.Request) {
	if s.Unlock == nil {
		Error(w, http.StatusNotFound, "not found")
		return
	}
	me, _ := PrincipalFrom(r.Context())
	id, err := settingsID(r, "id")
	if err == nil {
		err = s.Unlock.Forget(r.Context(), me, id)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
