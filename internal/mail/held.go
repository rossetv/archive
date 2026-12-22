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

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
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

type heldFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// hold keeps the raw message for an admin and records the outcome in the same
// transaction, so a resumed message is not held twice.
func (s *Service) hold(ctx context.Context, raw []byte, from string, e *message.Entity, uv uint32, uid imap.UID) (string, error) {
	if len(raw) > limits.HeldMailMaxBytes {
		return "dropped: too large to hold", nil
	}
	atts := []heldFile{}
	if err := eachAttachment(e, func(a attachment, r io.Reader) error {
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
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM held_mail`).Scan(&n); err != nil {
			return err
		}
		if n >= limits.HeldMailMaxCount {
			outcome = "dropped: held mail is full"
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, from, subjectOf(e.Header), now.Unix(), sha, size, string(meta), now.Add(limits.HeldMailTTL).Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE mail_seen SET outcome = ? WHERE uidvalidity = ? AND uid = ?`, outcome, uv, uid)
		return err
	})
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
	return s.acceptHeld(ctx, id, userID, false)
}

// AllowHeld files the held message as userID like AcceptHeld, and adds its
// sender to the allow-list for that user, so later mail from them is filed
// without being held.
func (s *Service) AllowHeld(ctx context.Context, id, userID int64) (int, error) {
	return s.acceptHeld(ctx, id, userID, true)
}

func (s *Service) acceptHeld(ctx context.Context, id, userID int64, allow bool) (int, error) {
	var sha, from string
	err := s.DB.R.QueryRowContext(ctx, `SELECT blob_sha256, from_addr FROM held_mail WHERE id = ?`, id).Scan(&sha, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	p, err := s.principal(ctx, userID)
	if err != nil {
		return 0, err
	}
	f, err := s.Files.Open(sha)
	if err != nil {
		return 0, err
	}
	raw, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return 0, err
	}
	cfg, err := s.Settings.Mail(ctx)
	if err != nil {
		return 0, err
	}
	n, err := s.file(ctx, p, raw, cfg.AcceptAddresses, "held/"+strconv.FormatInt(id, 10))
	if err != nil {
		return 0, err
	}
	// A forged "*@domain" sender must not allow the whole domain.
	if allow && from != "" && !strings.Contains(from, "*") {
		if _, err := s.DB.W.ExecContext(ctx, `INSERT OR REPLACE INTO mail_senders (address, user_id) VALUES (?, ?)`, strings.ToLower(from), userID); err != nil {
			return 0, err
		}
	}
	return n, s.DropHeld(ctx, id)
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
