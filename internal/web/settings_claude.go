package web

import (
	"context"
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

func (s *settingsAPI) connectorClient(ctx context.Context, c oauth.Client) api.ConnectorClient {
	out := api.ConnectorClient{ID: c.ID, User: api.Ref{ID: c.UserID, Name: s.userName(ctx, c.UserID)}, Since: settingsTime(c.Since)}
	if c.LastUsed > 0 {
		out.LastUsedAt = settingsTime(c.LastUsed)
	}
	return out
}

func (s *settingsAPI) myClaude(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me, _ := PrincipalFrom(ctx)
	cs, err := s.OAuth.Clients(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.MyClaudeResponse{Clients: []api.ConnectorClient{}}
	cfg, err := s.Store.SignIn(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	pub := s.publicURL(ctx)
	// Archive signs Claude in only at a saved address; a gateway needs an audience for it.
	out.SetUp = pub != ""
	if cfg.Mode == settings.ModeCloudflare {
		out.Mode, out.SetUp = "sso", cfg.MCPAudience != ""
		people, err := s.claudePeople(ctx)
		if err != nil {
			settingsFail(w, err)
			return
		}
		for _, x := range people {
			if x.User.ID == me.UserID {
				out.Connection = &x
			}
		}
	}
	if out.SetUp && pub != "" {
		out.URL = pub + "/mcp"
	}
	for _, c := range cs {
		if c.UserID == me.UserID {
			out.Clients = append(out.Clients, s.connectorClient(ctx, c))
		}
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) disconnectMyClaude(w http.ResponseWriter, r *http.Request) {
	me, _ := PrincipalFrom(r.Context())
	s.disconnectClaude(w, r, me.UserID)
}

func (s *settingsAPI) revokeUserClient(w http.ResponseWriter, r *http.Request) {
	user, err := settingsID(r, "user")
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.disconnectClaude(w, r, user)
}

// disconnectClaude ends one person's use of the client named in the path.
func (s *settingsAPI) disconnectClaude(w http.ResponseWriter, r *http.Request, user int64) {
	id, err := settingsID(r, "id")
	if err == nil {
		err = s.OAuth.RevokeUserClient(r.Context(), id, user)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "claude_client_revoked", "client": id, "name": s.userName(r.Context(), user)})
	w.WriteHeader(http.StatusNoContent)
}

// claudePeople lists who a gateway has signed Claude in for, latest used first.
func (s *settingsAPI) claudePeople(ctx context.Context) ([]api.ConnectorRecent, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT u.id, u.name, c.since, c.last_used FROM claude_use c JOIN users u ON u.id = c.user_id
		WHERE u.disabled = 0 ORDER BY c.last_used DESC, u.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []api.ConnectorRecent
	for rows.Next() {
		var id, since, last int64
		var name string
		if err := rows.Scan(&id, &name, &since, &last); err != nil {
			return nil, err
		}
		out = append(out, api.ConnectorRecent{User: api.Ref{ID: id, Name: name}, Since: settingsTime(since), At: settingsTime(last)})
	}
	return out, rows.Err()
}
