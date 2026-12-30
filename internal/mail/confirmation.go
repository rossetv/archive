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

// automatic reports mail no person is behind, such as a bounce or an
// out-of-office reply, which gets no answer.
func automatic(h message.Header) bool {
	if h.Has("Auto-Submitted") && firstWord(h.Get("Auto-Submitted")) != "no" {
		return true
	}
	return h.Has("Return-Path") && strings.TrimSpace(h.Get("Return-Path")) == "<>"
}

// recordOutcome writes what became of a message in place of was, "" for none, and
// does nothing where another is written already. With it goes the confirmation to
// send, so that neither is there without the other.
func (s *Service) recordOutcome(ctx context.Context, box string, uv uint32, uid msgUID, was, outcome string, c *confirmation) error {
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
		r, err := tx.ExecContext(ctx, `UPDATE mail_seen SET outcome = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND outcome = ?`, outcome, box, uv, uid, was)
		if err != nil || c == nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n == 0 {
			return err
		}
		if c.messageID != "" {
			// Met again under another number, as after a mailbox is renumbered: it was told of then.
			alike := "imported %"
			if outcome == virusRefused {
				alike = virusRefused
			}
			var before bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mail_seen WHERE message_id = ? AND outcome LIKE ?
				AND NOT (mailbox = ? AND uidvalidity = ? AND uid = ?))`, c.messageID, alike, box, uv, uid).Scan(&before); err != nil || before {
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
