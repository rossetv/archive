package web

import (
	"net/http"

	"github.com/rossetv/archive/internal/store"
)

func (s *settingsAPI) lastLetter(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	out, err := store.New(s.DB).LastLetter(r.Context(), p)
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) attributeExamples(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	out, err := store.New(s.DB).Examples(r.Context(), p)
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}
