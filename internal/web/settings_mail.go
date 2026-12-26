package web

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/ses"
	"github.com/rossetv/archive/internal/settings"
)

const (
	maxSenders = 500
	// The inbox is checked every 10 minutes unless set otherwise, and at most
	// once in 5 and at least once a day.
	defaultMailInterval = 10
	minMailInterval     = 5
	maxMailInterval     = 1440
)

func (s *settingsAPI) mailResponse(ctx context.Context) (api.MailSettingsResponse, error) {
	cfg, err := s.Store.SavedMail(ctx)
	if err != nil {
		return api.MailSettingsResponse{}, err
	}
	mailbox, amazon := cfg.ByKind()
	out := api.MailSettingsResponse{
		Kind: settings.KindIMAP, Region: cfg.SESRegion, Bucket: cfg.SESBucket, Folder: cfg.SESFolder, AccessKeyID: cfg.SESAccessKeyID,
		Server: cfg.Host, Port: cfg.Port, Login: cfg.Username,
		AcceptFor: strings.Join(mailbox, ", "), SESAcceptFor: strings.Join(amazon, ", "), ReadFolder: cfg.ReadFolder, ProcessedFolder: cfg.ProcessedFolder,
		RequireAuthenticatedSender: cfg.RequireAuthenticated, TrustedAuthservID: cfg.TrustedAuthservID,
		Senders:  []api.AllowedSender{},
		Status:   api.MailStatus{State: "unconfigured"},
		Security: cfg.Security, IntervalMinutes: cfg.IntervalMinutes, RecentSkipped: []api.SkippedMail{},
	}
	if cfg.IsSES() {
		out.Kind = settings.KindSES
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
	if out.SecretKey, err = s.statusOf(ctx, secrets.SESSecretKey, "mail"); err != nil {
		return out, err
	}
	conf, err := s.Store.Confirmations(ctx)
	if err != nil {
		return out, err
	}
	out.Confirmations = conf.On && s.publicURL(ctx) != ""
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
// document gets the inbox's fault or words that count nothing.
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
	kind, err := mailKind(req.Kind)
	if err != nil {
		settingsFail(w, err)
		return
	}
	ses := kind == settings.KindSES
	accept := splitAddresses(req.AcceptFor)
	if len(req.Senders) > maxSenders {
		settingsFail(w, settingsBad("there are too many senders"))
		return
	}
	for _, a := range accept {
		if !validEmail(a) {
			settingsFail(w, settingsBad("the address to accept mail for is not valid"))
			return
		}
	}
	// The secret of the kind chosen; the other kind's stays as it is, whatever the request says.
	secret, empty := req.Password, "the password is empty"
	if ses {
		secret, empty = req.SecretKey, "the secret access key is empty"
		if err := checkBucket(req.Region, req.Bucket); err != nil {
			settingsFail(w, err)
			return
		}
	} else {
		req.Server = strings.TrimSpace(req.Server)
		if req.Port < 0 || req.Port > 65535 || len(req.Server) > 253 {
			settingsFail(w, settingsBad("check the server and port"))
			return
		}
		switch req.Security {
		case "tls", "starttls", "none", "":
		default:
			settingsFail(w, settingsBad("choose tls, starttls or none for the connection"))
			return
		}
	}
	if secret.Present && secret.Value != nil && *secret.Value == "" {
		settingsFail(w, settingsBad(empty))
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
	var next settings.Mail
	me, _ := PrincipalFrom(ctx)
	// The settings and the senders are one page, judged and saved together.
	err = s.Store.ChangeWith(ctx, func(tx *sql.Tx) (map[string]any, error) {
		stored, err := senderOwners(ctx, tx)
		if err != nil {
			return nil, err
		}
		was, err := s.Store.SavedMail(ctx)
		if err != nil {
			return nil, err
		}
		if next, err = nextMail(was, req, kind); err != nil {
			return nil, err
		}
		conf, err := s.Store.Confirmations(ctx)
		if err != nil {
			return nil, err
		}
		if conf.On && accepts(accept, conf.From) {
			return nil, settingsBad("Confirmation emails are sent from " + conf.From + ", so the inbox can't accept it. Change Send from under Confirmation emails first.")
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
	// The secret is touched only once the rest is saved, so a failed save
	// leaves it as it was.
	if err == nil {
		name, host := next.Secret()
		err = s.saveSecret(ctx, name, host, secret)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	if s.Mail != nil {
		s.Mail.Trigger() // so a new interval or server takes effect now
	}
	detail := map[string]any{"setting": "mail", "kind": kind}
	if !ses {
		detail["security"] = next.Security
	}
	s.audit(r, seclog.SettingChanged, detail)
	s.getMail(w, r)
}

// saveSecret stores or removes a secret as the request asks. It is saved for one
// host: a new host drops it unless replaced here.
func (s *settingsAPI) saveSecret(ctx context.Context, name, host string, u api.SecretUpdate) error {
	switch {
	case u.Present && u.Value == nil:
		return s.Secrets.Remove(ctx, name)
	case u.Present:
		return s.Secrets.Set(ctx, name, host, *u.Value)
	}
	return s.Secrets.HostChanged(ctx, name, host)
}

// mailKind reads the kind of inbox a request names; none means a mailbox.
func mailKind(kind string) (string, error) {
	switch kind {
	case "", settings.KindIMAP:
		return settings.KindIMAP, nil
	case settings.KindSES:
		return settings.KindSES, nil
	}
	return "", settingsBad("choose imap or ses for the kind of inbox")
}

// checkBucket refuses a region or bucket name that cannot be part of Amazon's
// address. One not filled in yet is let be.
func checkBucket(region, bucket string) error {
	region, bucket = strings.TrimSpace(region), strings.TrimSpace(bucket)
	if region != "" && ses.Check(region, "bucket") != nil {
		return settingsBad("check the AWS region")
	}
	if bucket != "" && ses.Check("eu-west-1", bucket) != nil {
		return settingsBad("check the bucket name")
	}
	return nil
}

// nextMail is what a save of req leaves stored: the other kind's fields stay as
// they were.
func nextMail(was settings.Mail, req api.MailSettingsRequest, kind string) (settings.Mail, error) {
	next := was
	next.Kind, next.RequireAuthenticated = kind, req.RequireAuthenticatedSender
	next.AcceptAddresses, next.SESAcceptAddresses = was.ByKind()
	if kind == settings.KindSES {
		next.SESAcceptAddresses = splitAddresses(req.AcceptFor)
	} else {
		next.AcceptAddresses = splitAddresses(req.AcceptFor)
	}
	if req.IntervalMinutes != 0 {
		next.IntervalMinutes = req.IntervalMinutes
	}
	if next.IntervalMinutes == 0 {
		next.IntervalMinutes = defaultMailInterval
	}
	if next.IntervalMinutes < minMailInterval || next.IntervalMinutes > maxMailInterval {
		return next, settingsBad("check the inbox every 5 to 1440 minutes")
	}
	if kind == settings.KindSES {
		next.SESRegion, next.SESBucket = strings.TrimSpace(req.Region), strings.TrimSpace(req.Bucket)
		next.SESFolder, next.SESAccessKeyID = ses.Folder(req.Folder), strings.TrimSpace(req.AccessKeyID)
		return next, nil
	}
	// "none" is only ever what the admin chose; it is never worked out.
	security := req.Security
	if security == "" {
		// A save that leaves it out keeps what was chosen; it is worked out only for a new or changed port.
		switch {
		case was.Security != "" && req.Port == was.Port:
			security = was.Security
		case req.Port == 143:
			security = "starttls"
		default:
			security = "tls"
		}
	}
	next.Host, next.Port, next.Security, next.Username = req.Server, req.Port, security, strings.TrimSpace(req.Login)
	next.ReadFolder, next.ProcessedFolder = strings.TrimSpace(req.ReadFolder), strings.TrimSpace(req.ProcessedFolder)
	next.TrustedAuthservID = strings.TrimSpace(req.TrustedAuthservID)
	return next, nil
}

// accepts reports whether the inbox takes mail for address.
func accepts(inbox []string, address string) bool {
	return slices.ContainsFunc(inbox, func(a string) bool { return strings.EqualFold(a, address) })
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

// pollMail asks the mail service to check the inbox now; it does not wait.
func (s *settingsAPI) pollMail(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Store.Mail(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	name, _ := cfg.Secret()
	secret, err := s.Secrets.Status(r.Context(), name)
	if err != nil {
		settingsFail(w, err)
		return
	}
	reenter, fill := "Enter the mail password again, then save.", "Enter the server, the password and the address to accept mail for, then save."
	if cfg.IsSES() {
		reenter, fill = "Enter the secret access key again.", "Fill in the region, the bucket and the key first."
	}
	if secret.NeedsReentry {
		settingsFail(w, settingsConflict(reenter))
		return
	}
	if !cfg.SetUp() || len(cfg.AcceptAddresses) == 0 || !secret.Set {
		if cfg.IsSES() && cfg.SetUp() && secret.Set {
			fill = "Enter the address to accept mail for, then save."
		}
		settingsFail(w, settingsConflict(fill))
		return
	}
	s.Mail.Trigger()
	w.WriteHeader(http.StatusNoContent)
}

// testMail tries the saved inbox, or the values in the body before they are saved.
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
	mailTested(w, cfg, note, err)
}

func (s *settingsAPI) testTypedMail(w http.ResponseWriter, r *http.Request) {
	var req api.MailSettingsRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	kind, err := mailKind(req.Kind)
	if err != nil {
		settingsFail(w, err)
		return
	}
	if kind == settings.KindSES {
		s.testTypedBucket(w, r, req)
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
	mailTested(w, cfg, note, err)
}

func (s *settingsAPI) testTypedBucket(w http.ResponseWriter, r *http.Request, req api.MailSettingsRequest) {
	if err := checkBucket(req.Region, req.Bucket); err != nil {
		settingsFail(w, err)
		return
	}
	cfg := settings.Mail{
		Kind: settings.KindSES, SESRegion: strings.TrimSpace(req.Region), SESBucket: strings.TrimSpace(req.Bucket),
		SESFolder: ses.Folder(req.Folder), SESAccessKeyID: strings.TrimSpace(req.AccessKeyID),
	}
	var key *string
	if req.SecretKey.Present {
		if req.SecretKey.Value == nil || *req.SecretKey.Value == "" {
			settingsFail(w, settingsBad("enter the secret access key"))
			return
		}
		key = req.SecretKey.Value
	}
	note, err := s.Mail.TestConfig(r.Context(), cfg, key)
	mailTested(w, cfg, note, err)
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

func mailTested(w http.ResponseWriter, cfg settings.Mail, note string, err error) {
	res := api.TestResult{OK: true, Message: "Connected to the mailbox."}
	if cfg.IsSES() {
		res.Message = "Archive can open the bucket."
	}
	if note != "" {
		res.Message += " " + note
	}
	if err != nil {
		res = api.TestResult{Message: err.Error()}
	}
	JSON(w, http.StatusOK, res)
}
