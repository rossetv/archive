package mail

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/letter"
)

// confirmation is what a filed message's owner is to be told. It holds no
// address of the sender's: whom to write to is the account's alone.
type confirmation struct {
	user int64
	// inbox is the accepted address the message came to.
	subject, inbox string
	messageID      string
	files          []letter.File
}

// confirmable reports whether a message of which files were listed is to be
// confirmed. A bounce or an automatic reply never is.
func confirmable(h message.Header, files int) bool {
	kind, _, _ := h.ContentType()
	sender, _, _ := strings.Cut(fromAddress(h), "@")
	if strings.EqualFold(kind, "multipart/report") || sender == "mailer-daemon" ||
		h.Has("Return-Path") && strings.TrimSpace(h.Get("Return-Path")) == "<>" {
		return false
	}
	if !h.Has("Auto-Submitted") {
		return true
	}
	switch firstWord(h.Get("Auto-Submitted")) {
	case "no":
		return true
	case "auto-generated":
		// Archive's own emails are marked so and hold no file: answered, they
		// would be answered for ever. So are some out-of-office replies.
		return files > 0
	}
	return false
}

// recordOutcome writes what became of a message, unless that is written already,
// and with it the confirmation to send, so that neither is there without the other.
func (s *Service) recordOutcome(ctx context.Context, box string, uv uint32, uid msgUID, outcome string, c *confirmation) error {
	if c != nil {
		_, _, ready, err := s.Settings.ConfirmationsReady(ctx)
		if err != nil {
			return err
		}
		if !ready {
			c = nil
		}
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE mail_seen SET outcome = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND outcome = ''`, outcome, box, uv, uid)
		if err != nil || c == nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n == 0 {
			return err
		}
		if c.messageID != "" {
			// Met again under another number, as after a mailbox is renumbered: it was told of then.
			var before bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mail_seen WHERE message_id = ? AND outcome LIKE 'imported %'
				AND NOT (mailbox = ? AND uidvalidity = ? AND uid = ?))`, c.messageID, box, uv, uid).Scan(&before); err != nil || before {
				return err
			}
		}
		list, err := json.Marshal(c.files)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO confirmations (ref, user_id, subject, inbox_addr, files, at) VALUES (?, ?, ?, ?, ?, ?)`,
			messageRef(box, uv, uid), c.user, c.subject, c.inbox, string(list), s.Now().Unix())
		return err
	})
}
