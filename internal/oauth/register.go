package oauth

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/auth"
)

// maxLoopback bounds the loopback addresses one registration may list.
const maxLoopback = 4

const (
	regPerWindow = 30
	regWindow    = time.Hour
)

type regCount struct {
	start int64
	n     int
}

// allowRegistration counts registrations per client address in a fixed window.
func (s *Server) allowRegistration(r *http.Request) bool {
	ip := s.addr(r)
	// An IPv6 network hands one subscriber a whole /64, so count that.
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		ip = netip.PrefixFrom(a, 64).Masked().String()
	}
	now := s.now().Unix()
	s.regMu.Lock()
	defer s.regMu.Unlock()
	if s.regHits == nil {
		s.regHits = map[string]regCount{}
	}
	if len(s.regHits) >= regMaxKeys {
		oldest, at := "", int64(0)
		for k, w := range s.regHits {
			if now-w.start >= int64(regWindow.Seconds()) {
				delete(s.regHits, k)
			} else if oldest == "" || w.start < at {
				oldest, at = k, w.start
			}
		}
		if len(s.regHits) >= regMaxKeys {
			delete(s.regHits, oldest)
		}
	}
	w := s.regHits[ip]
	if now-w.start >= int64(regWindow.Seconds()) {
		w = regCount{start: now}
	}
	if w.n >= regPerWindow {
		return false
	}
	w.n++
	s.regHits[ip] = w
	return true
}

type registration struct {
	ClientName   string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.allowRegistration(r) {
		oauthErr(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many registrations")
		return
	}
	var req registration
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "bad JSON")
		return
	}
	allowed, err := s.allowedRedirects(r.Context())
	if err != nil {
		oauthErr(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	si, err := s.Settings.SignIn(r.Context())
	if err != nil {
		oauthErr(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > len(allowed)+maxLoopback {
		oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must list allowed addresses")
		return
	}
	for _, u := range req.RedirectURIs {
		if !slices.Contains(allowed, u) && (!si.AllowLoopbackRedirects || loopbackHost(u) == "") {
			oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect address not allowed")
			return
		}
	}
	name := req.ClientName
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	uris, _ := json.Marshal(req.RedirectURIs)
	clientID, _ := auth.NewToken()
	now := s.now().Unix()
	full := false
	err = s.DB.Write(r.Context(), func(tx *sql.Tx) error {
		// Registrations that never signed anyone in would otherwise pile up.
		if err := pruneTx(r.Context(), tx, now, ""); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM oauth_clients`).Scan(&n); err != nil {
			return err
		}
		if n >= maxClients {
			// Evict the oldest client that holds no token or code, so squatters
			// cannot lock real connectors out.
			res, err := tx.ExecContext(r.Context(), `DELETE FROM oauth_clients WHERE id = (
				SELECT c.id FROM oauth_clients c WHERE c.created_at < ? AND NOT EXISTS
					(SELECT 1 FROM oauth_tokens t WHERE t.client_id = c.client_id)
					AND NOT EXISTS (SELECT 1 FROM oauth_codes k WHERE k.client_id = c.client_id)
				ORDER BY c.created_at, c.id LIMIT 1)`, now-int64(recentClient.Seconds()))
			if err != nil {
				return err
			}
			if k, _ := res.RowsAffected(); k == 0 {
				full = true
				return nil
			}
		}
		_, err := tx.ExecContext(r.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris, created_at)
			VALUES (?, ?, ?, ?)`, clientID, name, string(uris), now)
		return err
	})
	if err != nil || full {
		oauthErr(w, http.StatusServiceUnavailable, "server_error", "cannot register now")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  clientID,
		"client_name":                name,
		"redirect_uris":              req.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}
