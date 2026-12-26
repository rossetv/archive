package web

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/confirm"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

func (s *settingsAPI) getConfirmations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.Store.Confirmations(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.ConfirmationSettingsResponse{
		On: cfg.On, Server: cfg.Host, Port: cfg.Port, Security: cfg.Security, Login: cfg.Username, From: cfg.From,
		PublicAddress: s.publicURL(ctx) != "", Version: versionOf(cfg),
	}
	if out.Security == "" {
		out.Security = "tls"
	}
	if out.Password, err = s.statusOf(ctx, secrets.SMTPPassword, health.Confirmations); err != nil {
		settingsFail(w, err)
		return
	}
	if s.Confirm != nil {
		message, at, err := s.Confirm.Problem(ctx)
		if err != nil {
			settingsFail(w, err)
			return
		}
		if message != "" {
			out.Problem = &api.ConfirmationProblem{At: at.UTC().Format(time.RFC3339), Message: message}
		}
	}
	JSON(w, http.StatusOK, out)
}

// confirmationsFrom reads the settings a request holds, checked as far as they are filled in.
func confirmationsFrom(req api.ConfirmationSettingsRequest, was settings.Confirmations) (settings.Confirmations, error) {
	cfg := settings.Confirmations{
		On: req.On, Host: strings.TrimSpace(req.Server), Port: req.Port, Security: req.Security,
		Username: strings.TrimSpace(req.Login), From: strings.TrimSpace(req.From),
	}
	if cfg.Port < 0 || cfg.Port > 65535 || len(cfg.Host) > 253 {
		return cfg, settingsBad("check the server and port")
	}
	switch cfg.Security {
	case "tls", "starttls", "none":
	case "":
		// As for a mailbox: "none" is only ever what the admin chose.
		switch {
		case was.Security != "" && cfg.Port == was.Port:
			cfg.Security = was.Security
		case cfg.Port == 587:
			cfg.Security = "starttls"
		default:
			cfg.Security = "tls"
		}
	default:
		return cfg, settingsBad("choose tls, starttls or none for the connection")
	}
	if cfg.Port == 0 {
		cfg.Port = map[string]int{"tls": 465, "starttls": 587, "none": 25}[cfg.Security]
	}
	if cfg.From != "" && !validEmail(cfg.From) {
		return cfg, settingsBad("the address to send from is not valid")
	}
	if req.Password.Present && req.Password.Value != nil && *req.Password.Value == "" {
		return cfg, settingsBad("the password is empty")
	}
	return cfg, nil
}

func (s *settingsAPI) putConfirmations(w http.ResponseWriter, r *http.Request) {
	var req api.ConfirmationSettingsRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	var next settings.Confirmations
	err := s.Store.ChangeWith(ctx, func(*sql.Tx) (map[string]any, error) {
		was, err := s.Store.Confirmations(ctx)
		if err != nil {
			return nil, err
		}
		if req.Version != "" && req.Version != versionOf(was) {
			return nil, errStale
		}
		if next, err = confirmationsFrom(req, was); err != nil {
			return nil, err
		}
		if next.On && (next.Host == "" || next.From == "") {
			return nil, settingsBad("Enter the server and the address to send from.")
		}
		inbox, err := s.Store.Mail(ctx)
		if err != nil {
			return nil, err
		}
		if accepts(inbox.AcceptAddresses, next.From) {
			return nil, settingsBad("The inbox accepts this address, so Archive could end up answering its own emails. Send from another one.")
		}
		return map[string]any{settings.KeyConfirmations: next}, nil
	})
	// The password is touched only once the rest is saved, as on the email page.
	if err == nil {
		err = s.saveSecret(ctx, secrets.SMTPPassword, next.Host, req.Password)
	}
	if err == nil && s.Confirm != nil {
		err = s.Confirm.Retry(context.WithoutCancel(ctx))
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "confirmations", "security": next.Security})
	s.getConfirmations(w, r)
}

// testConfirmations emails whoever is signed in, and nobody else, with the saved
// settings or with those in the body before they are saved.
func (s *settingsAPI) testConfirmations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, settingsMaxBody))
	if err != nil {
		settingsFail(w, settingsBad("invalid request"))
		return
	}
	saved, err := s.Store.Confirmations(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	cfg, password := saved, (*string)(nil)
	if b := string(bytes.TrimSpace(body)); b != "" && b != "{}" {
		var req api.ConfirmationSettingsRequest
		r.Body = io.NopCloser(bytes.NewReader(body))
		if !settingsDecode(w, r, &req) {
			return
		}
		if cfg, err = confirmationsFrom(req, saved); err != nil {
			settingsFail(w, err)
			return
		}
		// A removed password is nothing to a server that is given no login.
		if req.Password.Present {
			if req.Password.Value == nil && cfg.Username != "" {
				settingsFail(w, settingsBad("enter the password"))
				return
			}
			password = req.Password.Value
		}
		// Sending the saved password with less protection than it is saved with is worth a line.
		if password == nil && cfg.Username != "" && protection(cfg.Security) < protection(saved.Security) {
			s.audit(r, seclog.SettingChanged, map[string]any{"setting": "confirmations", "tested": true, "security": cfg.Security})
		}
	}
	me, _ := PrincipalFrom(ctx)
	u, err := s.Auth.GetUser(ctx, me.UserID)
	if err != nil {
		settingsFail(w, err)
		return
	}
	res := api.TestResult{OK: true, Message: "Sent to " + u.Email + "."}
	var failure *confirm.Failure
	switch err := s.Confirm.Test(ctx, cfg, password, u.Email); {
	case errors.As(err, &failure):
		res = api.TestResult{Message: failure.Message}
	case err != nil:
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, res)
}
