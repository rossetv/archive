package web

import (
	"context"
	"database/sql"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const (
	maxSenders = 500
	// The mailbox is checked every 10 minutes unless set otherwise, and at most
	// once in 5 and at least once a day.
	defaultMailInterval = 10
	minMailInterval     = 5
	maxMailInterval     = 1440
)

func (s *settingsAPI) mailResponse(ctx context.Context) (api.MailSettingsResponse, error) {
	cfg, err := s.Store.Mail(ctx)
	if err != nil {
		return api.MailSettingsResponse{}, err
	}
	out := api.MailSettingsResponse{
		Server: cfg.Host, Port: cfg.Port, Login: cfg.Username,
		AcceptFor: strings.Join(cfg.AcceptAddresses, ", "), ReadFolder: cfg.ReadFolder, ProcessedFolder: cfg.ProcessedFolder,
		RequireAuthenticatedSender: cfg.RequireAuthenticated, TrustedAuthservID: cfg.TrustedAuthservID,
		Senders:  []api.AllowedSender{},
		Status:   api.MailStatus{State: "unconfigured"},
		Security: cfg.Security, IntervalMinutes: cfg.IntervalMinutes, RecentSkipped: []api.SkippedMail{},
	}
	if out.Security == "" {
		out.Security = "tls"
	}
	if out.IntervalMinutes == 0 {
		out.IntervalMinutes = defaultMailInterval
	}
	if out.Password, err = s.statusOf(ctx, secrets.MailPassword, "mail"); err != nil {
		return out, err
	}
	if s.Mail != nil {
		st, err := s.Mail.Status(ctx)
		if err != nil {
			return out, err
		}
		out.Status = api.MailStatus{State: st.State, Message: st.Message, MessagesToday: st.MessagesToday}
		if !st.CheckedAt.IsZero() {
			out.Status.CheckedAt = st.CheckedAt.UTC().Format(time.RFC3339)
			out.LastCheckAt = out.Status.CheckedAt
		}
		out.RecentSkippedMore = st.SkippedMore
		for _, k := range st.RecentSkipped {
			out.RecentSkipped = append(out.RecentSkipped, api.SkippedMail{At: k.At.UTC().Format(time.RFC3339), From: k.From, Subject: k.Subject, Outcome: k.Outcome})
		}
	}
	rows, err := s.DB.R.QueryContext(ctx, `SELECT m.address, u.id, u.name FROM mail_senders m JOIN users u ON u.id = m.user_id ORDER BY m.address`)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a api.AllowedSender
		if err := rows.Scan(&a.Address, &a.User.ID, &a.User.Name); err != nil {
			return out, err
		}
		out.Senders = append(out.Senders, a)
	}
	return out, rows.Err()
}

func (s *settingsAPI) getMail(w http.ResponseWriter, r *http.Request) {
	out, err := s.mailResponse(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	// A count of documents is for someone who may see them all.
	if id, _ := IdentityFrom(r.Context()); !id.Principal.AllCollections {
		for i := range out.RecentSkipped {
			out.RecentSkipped[i].Outcome = mail.WithoutFiled(out.RecentSkipped[i].Outcome)
		}
	}
	JSON(w, http.StatusOK, out)
}

// validSender accepts an address, or "*@domain" for everyone at a domain.
func validSender(a string) bool {
	domain, all := strings.CutPrefix(a, "*@")
	if all {
		return domain != "" && !strings.ContainsAny(domain, "*@") && validEmail(a)
	}
	return !strings.Contains(a, "*") && validEmail(a)
}

// splitAddresses reads a list of addresses separated by commas, semicolons or spaces.
func splitAddresses(s string) []string {
	out := []string{}
	for _, a := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		out = append(out, strings.ToLower(a))
	}
	return out
}

func (s *settingsAPI) putMail(w http.ResponseWriter, r *http.Request) {
	var req api.MailSettingsRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	req.Server = strings.TrimSpace(req.Server)
	accept := splitAddresses(req.AcceptFor)
	if req.Port < 0 || req.Port > 65535 || len(req.Server) > 253 || len(req.Senders) > maxSenders {
		settingsFail(w, settingsBad("check the server and port"))
		return
	}
	for _, a := range accept {
		if !validEmail(a) {
			settingsFail(w, settingsBad("the address to accept mail for is not valid"))
			return
		}
	}
	if req.Password.Present && req.Password.Value != nil && *req.Password.Value == "" {
		settingsFail(w, settingsBad("the password is empty"))
		return
	}
	type sender struct {
		addr string
		user int64
	}
	var senders []sender
	for _, in := range req.Senders {
		a := strings.ToLower(strings.TrimSpace(in.Address))
		if !validSender(a) {
			settingsFail(w, settingsBad("a sender address is not valid; use name@example.com, or *@example.com for a whole domain"))
			return
		}
		if u, err := s.Auth.GetUser(ctx, in.UserID); err != nil || u.Disabled {
			settingsFail(w, settingsBad("a sender is filed as an unknown user"))
			return
		}
		senders = append(senders, sender{a, in.UserID})
	}
	cfg, err := s.Store.Mail(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	// "none" is only ever what the admin chose; it is never worked out.
	security := req.Security
	switch security {
	case "tls", "starttls", "none":
	case "":
		// A save that leaves it out keeps what was chosen; it is worked out only for a new or changed port.
		switch {
		case cfg.Security != "" && req.Port == cfg.Port:
			security = cfg.Security
		case req.Port == 143:
			security = "starttls"
		default:
			security = "tls"
		}
	default:
		settingsFail(w, settingsBad("choose tls, starttls or none for the connection"))
		return
	}
	interval := req.IntervalMinutes
	if interval == 0 {
		interval = cfg.IntervalMinutes
	}
	if interval == 0 {
		interval = defaultMailInterval
	}
	if interval < minMailInterval || interval > maxMailInterval {
		settingsFail(w, settingsBad("check the mailbox every 5 to 1440 minutes"))
		return
	}
	next := settings.Mail{
		Host: req.Server, Port: req.Port, Security: security, Username: strings.TrimSpace(req.Login), AcceptAddresses: accept,
		ReadFolder: strings.TrimSpace(req.ReadFolder), ProcessedFolder: strings.TrimSpace(req.ProcessedFolder),
		IntervalMinutes: interval, RequireAuthenticated: req.RequireAuthenticatedSender, TrustedAuthservID: strings.TrimSpace(req.TrustedAuthservID),
	}
	me, _ := PrincipalFrom(ctx)
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if !me.AllCollections {
			owners := map[string]int64{}
			for _, sd := range senders {
				owners[sd.addr] = sd.user
			}
			stored, err := senderOwners(ctx, tx)
			if err != nil {
				return err
			}
			if !maps.Equal(owners, stored) {
				return errNeedsAllCollections
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_senders`); err != nil {
			return err
		}
		for _, sd := range senders {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO mail_senders (address, user_id) VALUES (?, ?)`, sd.addr, sd.user); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = s.Store.Put(ctx, settings.KeyMail, next)
	}
	// The password is touched only once the rest is saved, so a failed save
	// leaves it as it was.
	if err == nil {
		switch {
		case req.Password.Present && req.Password.Value == nil:
			err = s.Secrets.Remove(ctx, secrets.MailPassword)
		case req.Password.Present:
			err = s.Secrets.Set(ctx, secrets.MailPassword, next.Host, *req.Password.Value)
		default:
			// A saved password is for one host: a new host drops it unless replaced here.
			err = s.Secrets.HostChanged(ctx, secrets.MailPassword, next.Host)
		}
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	if s.Mail != nil {
		s.Mail.Trigger() // so a new interval or server takes effect now
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "mail", "security": security})
	s.getMail(w, r)
}

func senderOwners(ctx context.Context, tx *sql.Tx) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT address, user_id FROM mail_senders`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	owners := map[string]int64{}
	for rows.Next() {
		var addr string
		var user int64
		if err := rows.Scan(&addr, &user); err != nil {
			return nil, err
		}
		owners[addr] = user
	}
	return owners, rows.Err()
}

// pollMail asks the mail service to check the mailbox now; it does not wait.
func (s *settingsAPI) pollMail(w http.ResponseWriter, _ *http.Request) {
	s.Mail.Trigger()
	w.WriteHeader(http.StatusNoContent)
}

func (s *settingsAPI) testMail(w http.ResponseWriter, r *http.Request) {
	res := api.TestResult{OK: true, Message: "Connected to the mailbox."}
	if err := s.Mail.Test(r.Context()); err != nil {
		res = api.TestResult{Message: err.Error()}
	}
	JSON(w, http.StatusOK, res)
}
