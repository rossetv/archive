package web

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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
		me, _ := PrincipalFrom(ctx)
		out.Status = api.MailStatus{State: st.State, Message: mailMessage(me, st), ChecksBegun: st.ChecksBegun, ChecksDone: st.ChecksDone}
		if !st.CheckedAt.IsZero() {
			out.Status.CheckedAt = st.CheckedAt.UTC().Format(time.RFC3339)
			out.LastCheckAt = out.Status.CheckedAt
		}
		// Unfiled mail belongs to no collection yet.
		if seesEverything(me) {
			out.Status.MessagesToday, out.Status.Read = st.MessagesToday, st.Read
			out.RecentSkippedMore = st.SkippedMore
			for _, k := range st.RecentSkipped {
				out.RecentSkipped = append(out.RecentSkipped, api.SkippedMail{At: k.At.UTC().Format(time.RFC3339), From: k.From, Subject: k.Subject, Outcome: k.Outcome})
			}
		}
	}
	// Read first: a sender added while the list is read then refuses the next save.
	owners, err := senderOwners(ctx, s.DB.R)
	if err != nil {
		return out, err
	}
	out.Version = mailVersion(cfg, owners)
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

// mailMessage is the inbox's status as p may read it: whoever does not see every
// document gets the mailbox's fault or words that count nothing.
func mailMessage(p authz.Principal, st mail.Status) string {
	switch {
	case seesEverything(p):
		return st.Message
	case st.Fault != "":
		return st.Fault
	case st.State == "error":
		return "Some email couldn't be filed and will be tried again"
	}
	return ""
}

func (s *settingsAPI) getMail(w http.ResponseWriter, r *http.Request) {
	out, err := s.mailResponse(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// validSender accepts an address, or "*@domain" for everyone at a domain.
func validSender(a string) bool {
	domain, all := strings.CutPrefix(a, "*@")
	if all {
		return domain != "" && !strings.ContainsAny(domain, "*@") && validEmail(a)
	}
	at := strings.LastIndex(a, "@")
	return at > 0 && at < len(a)-1 && !strings.Contains(a, "*") && validEmail(a)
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
		if strings.HasPrefix(a, "@") {
			a = "*" + a
		}
		if !validSender(a) {
			settingsFail(w, settingsBad(fmt.Sprintf(`the sender "%s" is not an address; use name@example.com, or *@example.com for a whole domain`, strings.TrimSpace(in.Address))))
			return
		}
		if u, err := s.Auth.GetUser(ctx, in.UserID); err != nil || u.Disabled {
			settingsFail(w, settingsBad(fmt.Sprintf(`the sender "%s" is filed as an unknown user`, a)))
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
	// The settings and the senders are one page, judged and saved together.
	err = s.Store.ChangeWith(ctx, func(tx *sql.Tx) (map[string]any, error) {
		stored, err := senderOwners(ctx, tx)
		if err != nil {
			return nil, err
		}
		was, err := s.Store.Mail(ctx)
		if err != nil {
			return nil, err
		}
		if req.Version != "" && req.Version != mailVersion(was, stored) {
			return nil, errStale
		}
		owners := map[string]int64{}
		for _, sd := range senders {
			owners[sd.addr] = sd.user
		}
		if !me.AllCollections && !maps.Equal(owners, stored) {
			return nil, errNeedsAllCollections
		}
		// Without a version every stored sender must still be sent, filed as before.
		if req.Version == "" {
			for addr, user := range stored {
				if owners[addr] != user {
					return nil, errStale
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_senders`); err != nil {
			return nil, err
		}
		for _, sd := range senders {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO mail_senders (address, user_id) VALUES (?, ?)`, sd.addr, sd.user); err != nil {
				return nil, err
			}
		}
		return map[string]any{settings.KeyMail: next}, nil
	})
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

// mailVersion stands for what the email page saves, apart from the password.
func mailVersion(cfg settings.Mail, owners map[string]int64) string {
	return versionOf([]any{cfg, owners})
}

func senderOwners(ctx context.Context, q querier) (map[string]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT address, user_id FROM mail_senders`)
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
func (s *settingsAPI) pollMail(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Store.Mail(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	password, err := s.Secrets.Status(r.Context(), secrets.MailPassword)
	if err != nil {
		settingsFail(w, err)
		return
	}
	if password.NeedsReentry {
		settingsFail(w, settingsConflict("Enter the mail password again, then save."))
		return
	}
	if cfg.Host == "" || len(cfg.AcceptAddresses) == 0 || !password.Set {
		settingsFail(w, settingsConflict("Enter the server, the password and the address to accept mail for, then save."))
		return
	}
	s.Mail.Trigger()
	w.WriteHeader(http.StatusNoContent)
}

// testMail tries the saved mailbox, or the values in the body before they are saved.
func (s *settingsAPI) testMail(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, settingsMaxBody))
	if err != nil {
		settingsFail(w, settingsBad("invalid request"))
		return
	}
	// The pages send {} for a request with nothing to say.
	if b := string(bytes.TrimSpace(body)); b != "" && b != "{}" {
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.testTypedMail(w, r)
		return
	}
	cfg, err := s.Store.Mail(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	var note string
	if err = s.Mail.Test(r.Context()); err == nil {
		note, err = s.Mail.TestConfig(r.Context(), cfg, nil)
	}
	mailTested(w, note, err)
}

func (s *settingsAPI) testTypedMail(w http.ResponseWriter, r *http.Request) {
	var req api.MailSettingsRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	cfg := settings.Mail{
		Host: strings.TrimSpace(req.Server), Port: req.Port, Security: req.Security, Username: strings.TrimSpace(req.Login),
		ReadFolder: strings.TrimSpace(req.ReadFolder), ProcessedFolder: strings.TrimSpace(req.ProcessedFolder),
	}
	switch {
	case cfg.Host == "":
		settingsFail(w, settingsBad("enter the server"))
		return
	case cfg.Port < 1 || cfg.Port > 65535 || len(cfg.Host) > 253:
		settingsFail(w, settingsBad("check the server and port"))
		return
	}
	switch cfg.Security {
	case "tls", "starttls", "none":
	case "":
		cfg.Security = "tls"
		if cfg.Port == 143 {
			cfg.Security = "starttls"
		}
	default:
		settingsFail(w, settingsBad("choose tls, starttls or none for the connection"))
		return
	}
	var password *string
	if req.Password.Present {
		if req.Password.Value == nil || *req.Password.Value == "" {
			settingsFail(w, settingsBad("enter the mail password"))
			return
		}
		password = req.Password.Value
	}
	if password == nil {
		// Sending the saved password with less protection than it is saved with is worth a line.
		saved, err := s.Store.Mail(r.Context())
		if err != nil {
			settingsFail(w, err)
			return
		}
		if protection(cfg.Security) < protection(saved.Security) {
			s.audit(r, seclog.SettingChanged, map[string]any{"setting": "mail", "tested": true, "security": cfg.Security})
		}
	}
	note, err := s.Mail.TestConfig(r.Context(), cfg, password)
	mailTested(w, note, err)
}

// protection ranks a connection setting by how it guards the password; unset is TLS.
func protection(security string) int {
	switch security {
	case "none":
		return 0
	case "starttls":
		return 1
	}
	return 2
}

func mailTested(w http.ResponseWriter, note string, err error) {
	res := api.TestResult{OK: true, Message: "Connected to the mailbox."}
	if note != "" {
		res.Message += " " + note
	}
	if err != nil {
		res = api.TestResult{Message: err.Error()}
	}
	JSON(w, http.StatusOK, res)
}
