package mail

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// ErrNotFound means no held message has that id.
var ErrNotFound = errors.New("mail: held message not found")

// ErrNoUser means the user to file a held message for is unknown or disabled.
var ErrNoUser = errors.New("mail: no such user")

// Held is a message waiting for an admin.
type Held struct {
	ID         int64
	From       string
	Subject    string
	ReceivedAt time.Time
	Files      int
}

// Allowed is what allowing a sender did.
type Allowed struct {
	// Released are the held messages filed, the chosen one first.
	Released  []int64
	Documents int
	// Unverified counts the sender's messages still held because the sender
	// check did not vouch for them.
	Unverified int
}

type heldFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// hold keeps the raw message for an admin and records the outcome in the same
// transaction, so a resumed message is not held twice. Nor is one met again
// after its folder was renumbered or the mailbox settings changed, even when an
// admin has since decided on it. Under the same folder numbering a new UID means
// a person moved it back, so it is held again.
func (s *Service) hold(ctx context.Context, raw []byte, from string, e *message.Entity, box string, uv uint32, uid imap.UID) (string, error) {
	if len(raw) > limits.HeldMailMaxBytes {
		return "dropped: too large to hold", nil
	}
	atts := []heldFile{}
	if _, err := eachAttachment(e, func(a attachment, r io.Reader) error {
		n, _ := io.Copy(io.Discard, r)
		atts = append(atts, heldFile{Name: a.Name, Size: n})
		return nil // an undecodable part is listed with the size read so far
	}); err != nil {
		return "", err
	}
	meta, err := json.Marshal(atts)
	if err != nil {
		return "", err
	}
	sha, size, err := s.Files.Put(ctx, bytes.NewReader(raw), limits.HeldMailMaxBytes)
	if err != nil {
		return "", err
	}
	outcome := "held"
	now := s.Now()
	var present, before bool
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(max(blob_sha256 = ?1), 0),
			EXISTS (SELECT 1 FROM mail_seen WHERE sha256 = ?1 AND outcome = 'held' AND NOT (mailbox = ?2 AND uidvalidity = ?3))
			FROM held_mail`, sha, box, uv).Scan(&n, &present, &before); err != nil {
			return err
		}
		switch {
		case present || before:
		case n >= limits.HeldMailMaxCount:
			outcome = "dropped: held mail is full"
		default:
			if _, err := tx.ExecContext(ctx, `INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, from, subjectOf(e.Header), now.Unix(), sha, size, string(meta), now.Add(limits.HeldMailTTL).Unix()); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE mail_seen SET outcome = ?, sha256 = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ?`, outcome, sha, box, uv, uid)
		return err
	})
	if err == nil && before && !present {
		// It is moved away with nothing held, so say where it went.
		s.noteSkipped(ctx, "held-before/"+sha, e.Header, "Held before, so not held again")
	}
	return outcome, err
}

// PruneHeld removes held messages past their expiry, noting each one in the
// skipped list and the security log.
func (s *Service) PruneHeld(ctx context.Context) error {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, from_addr, subject, received_at FROM held_mail WHERE expires_at <= ?`, s.Now().Unix())
	if err != nil {
		return err
	}
	type expired struct {
		id, received  int64
		from, subject string
	}
	var gone []expired
	for rows.Next() {
		var x expired
		if err := rows.Scan(&x.id, &x.from, &x.subject, &x.received); err != nil {
			_ = rows.Close()
			return err
		}
		gone = append(gone, x)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range gone {
		r, err := s.DB.W.ExecContext(ctx, `DELETE FROM held_mail WHERE id = ?`, x.id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			continue
		}
		s.noteSkippedFrom(ctx, "held-expired/"+strconv.FormatInt(x.id, 10)+"/"+strconv.FormatInt(x.received, 10), x.from, x.subject,
			"Held mail expired after 30 days without a decision")
		if s.SecLog != nil {
			if err := s.SecLog.Write(ctx, seclog.HeldDropped, nil, "", map[string]any{"held": x.id, "expired": true}); err != nil {
				slog.Warn("expired held mail not logged", "held", x.id, "err", err)
			}
		}
	}
	return nil
}

// ListHeld returns the held messages, newest first.
func (s *Service) ListHeld(ctx context.Context) ([]Held, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, from_addr, subject, received_at, json_array_length(attachments) FROM held_mail ORDER BY received_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Held{}
	for rows.Next() {
		var h Held
		var at int64
		if err := rows.Scan(&h.ID, &h.From, &h.Subject, &at, &h.Files); err != nil {
			return nil, err
		}
		h.ReceivedAt = time.Unix(at, 0).UTC()
		out = append(out, h)
	}
	return out, rows.Err()
}

// AcceptHeld files the held message as userID and removes it from the held
// list. It returns the number of documents the message gave. A repeat after a
// failure makes no second document.
func (s *Service) AcceptHeld(ctx context.Context, id, userID int64) (int, error) {
	a, err := s.acceptHeld(ctx, id, userID, false)
	return a.Documents, err
}

// AllowHeld files the held message as userID like AcceptHeld, and adds its
// sender to the allow-list for that user, so later mail from them is filed
// without being held. What else is held from that sender is filed too, if it
// passes the check their later mail will have to pass; the rest stays held.
func (s *Service) AllowHeld(ctx context.Context, id, userID int64) (Allowed, error) {
	return s.acceptHeld(ctx, id, userID, true)
}

func (s *Service) acceptHeld(ctx context.Context, id, userID int64, allow bool) (Allowed, error) {
	var a Allowed
	var sha, from string
	err := s.DB.R.QueryRowContext(ctx, `SELECT blob_sha256, from_addr FROM held_mail WHERE id = ?`, id).Scan(&sha, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	p, err := s.principal(ctx, userID)
	if err != nil {
		return a, err
	}
	raw, err := s.heldRaw(sha)
	if err != nil {
		return a, err
	}
	cfg, err := s.Settings.Mail(ctx)
	if err != nil {
		return a, err
	}
	n, err := s.file(ctx, p, raw, cfg.AcceptAddresses, "held/"+sha)
	if err != nil {
		return a, err
	}
	// A forged "*@domain" sender must not allow the whole domain.
	allow = allow && from != "" && !strings.Contains(from, "*")
	if allow {
		if _, err := s.DB.W.ExecContext(ctx, `INSERT OR REPLACE INTO mail_senders (address, user_id) VALUES (?, ?)`, strings.ToLower(from), userID); err != nil {
			return a, err
		}
	}
	if err := s.DropHeld(ctx, id); err != nil {
		return a, err
	}
	a.Released, a.Documents = []int64{id}, n
	if allow {
		s.fileHeldFrom(ctx, p, cfg, from, &a)
	}
	return a, nil
}

// fileHeldFrom files what is held from a newly allowed sender and passes the
// sender check. A message that fails here, or gives no document, stays held for
// the admin to see.
func (s *Service) fileHeldFrom(ctx context.Context, p authz.Principal, cfg settings.Mail, from string, a *Allowed) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, blob_sha256 FROM held_mail WHERE from_addr = ? COLLATE NOCASE ORDER BY id`, from)
	if err != nil {
		slog.Warn("held mail not listed", "err", err)
		return
	}
	defer func() { _ = rows.Close() }()
	type message struct {
		id  int64
		sha string
	}
	var held []message
	for rows.Next() {
		var m message
		if err := rows.Scan(&m.id, &m.sha); err != nil {
			slog.Warn("held mail not listed", "err", err)
			return
		}
		held = append(held, m)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("held mail not listed", "err", err)
		return
	}
	_ = rows.Close()
	for _, m := range held {
		raw, err := s.heldRaw(m.sha)
		if err != nil {
			slog.Warn("held mail not filed", "held", m.id, "err", err)
			continue
		}
		e, err := readEntity(raw)
		if err != nil || !strings.EqualFold(fromAddress(e.Header), from) {
			continue
		}
		if cfg.RequireAuthenticated && !authenticated(e.Header, trustedAuthserv(cfg), fromAddress(e.Header)) {
			a.Unverified++
			continue
		}
		n, err := s.file(ctx, p, raw, cfg.AcceptAddresses, "held/"+m.sha)
		if err == nil && n > 0 {
			if err = s.DropHeld(ctx, m.id); err == nil {
				a.Released = append(a.Released, m.id)
			}
			a.Documents += n
		}
		if err != nil {
			slog.Warn("held mail not filed", "held", m.id, "err", err)
		}
	}
}

func (s *Service) heldRaw(sha string) ([]byte, error) {
	f, err := s.Files.Open(sha)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// DropHeld discards a held message.
func (s *Service) DropHeld(ctx context.Context, id int64) error {
	r, err := s.DB.W.ExecContext(ctx, `DELETE FROM held_mail WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
