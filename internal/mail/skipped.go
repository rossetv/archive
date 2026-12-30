package mail

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/limits"
)

const (
	// skippedKeep is how long a skipped message stays listed.
	skippedKeep = 7 * 24 * time.Hour
	// skippedShown caps the list an admin sees.
	skippedShown = 20
	// noAttachments is the one note that reports no loss.
	noAttachments = "No attachments, so nothing was filed"
)

// Skipped is a message, or part of one, that was seen but not filed.
type Skipped struct {
	At      time.Time
	From    string
	Subject string
	Outcome string
}

// noteOutcome records a message outcome nobody would otherwise see; outcomes
// that filed or held the message need no note.
func (s *Service) noteOutcome(ctx context.Context, ref string, h message.Header, outcome string) {
	var text string
	switch outcome {
	case "skipped: message too large":
		text = fmt.Sprintf("Message too large (over %d MB)", limits.MaxUploadBytes>>20)
	case unreadable:
		text = "Message could not be read"
	case "dropped: too large to hold":
		text = "From an unknown sender and too large to hold; dropped"
	case droppedFull:
		text = "From an unknown sender and held mail is full; dropped"
	case droppedShare:
		text = "From an unknown sender whose domain has used up its share of held mail; dropped"
	case virusRefused:
		text = "Amazon’s virus check found a virus, so nothing of it was taken"
	default:
		return
	}
	s.noteSkipped(ctx, ref, h, text)
}

// noteParts records what a filed message held that did not become a document
// and has no note of its own.
func (s *Service) noteParts(ctx context.Context, ref string, h message.Header, w walked, unread int) {
	switch {
	case unread == 1:
		s.noteSkipped(ctx, ref+":unread", h, "1 attachment could not be read")
	case unread > 1:
		s.noteSkipped(ctx, ref+":unread", h, fmt.Sprintf("%d attachments could not be read", unread))
	}
	switch {
	case w.broken:
		s.noteSkipped(ctx, ref+":damaged", h, "The message is damaged; part of it may be missing")
	case w.files == 0 && unread == 0 && !w.partial:
		s.noteSkipped(ctx, ref+":empty", h, noAttachments)
	}
}

// noteLeft says that a message was kept because not all of it was read or filed,
// what was not, and where it is. It takes the place of what an earlier filing said.
func (s *Service) noteLeft(ctx context.Context, ref string, h message.Header, partial bool, over []string, where string) {
	ref += ":left"
	if _, err := s.DB.W.ExecContext(ctx, `DELETE FROM mail_skipped WHERE ref = ?`, ref); err != nil {
		slog.Warn("skipped mail not updated", "err", err)
	}
	var says []string
	if partial {
		says = append(says, "Not all of the message could be read, so files may be missing")
	}
	if len(over) > 0 {
		says = append(says, fmt.Sprintf("Archive files %d files of a message at a time, so these were not filed: %s", limits.MaxMailFiles, strings.Join(over, ", ")))
	}
	if len(says) > 0 {
		s.noteSkipped(ctx, ref, h, strings.Join(append(says, "The message is "+where), ". "))
	}
}

// noteSkipped records one skipped item; a repeat with the same ref is ignored.
func (s *Service) noteSkipped(ctx context.Context, ref string, h message.Header, outcome string) {
	s.noteSkippedFrom(ctx, ref, fromAddress(h), subjectOf(h), outcome)
}

func (s *Service) noteSkippedFrom(ctx context.Context, ref, from, subject, outcome string) {
	_, err := s.DB.W.ExecContext(ctx, `INSERT OR IGNORE INTO mail_skipped (at, from_addr, subject, outcome, ref) VALUES (?, ?, ?, ?, ?)`,
		s.Now().Unix(), from, shorten(subject), outcome, ref)
	if err != nil {
		slog.Warn("skipped mail not recorded", "err", err)
	}
}

// nameSkipped says whose message a skipped item is.
func (s *Service) nameSkipped(ctx context.Context, ref string, h message.Header) {
	if _, err := s.DB.W.ExecContext(ctx, `UPDATE mail_skipped SET from_addr = ?, subject = ? WHERE ref = ?`, fromAddress(h), shorten(subjectOf(h)), ref); err != nil {
		slog.Warn("skipped mail not named", "err", err)
	}
}

// shorten keeps a name or subject to a length that fits a list.
func shorten(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= 120 {
		return s
	}
	return string([]rune(s)[:119]) + "…"
}

// RecentSkipped returns what was left unfiled in the last week: losses first,
// then mail with nothing attached, each newest first.
func (s *Service) RecentSkipped(ctx context.Context) ([]Skipped, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT at, from_addr, subject, outcome FROM mail_skipped
		WHERE at >= ? ORDER BY outcome = ?, at DESC, id DESC LIMIT ?`, s.Now().Add(-skippedKeep).Unix(), noAttachments, skippedShown)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Skipped{}
	for rows.Next() {
		var k Skipped
		var at int64
		if err := rows.Scan(&at, &k.From, &k.Subject, &k.Outcome); err != nil {
			return nil, err
		}
		k.At = time.Unix(at, 0).UTC()
		out = append(out, k)
	}
	return out, rows.Err()
}

// skippedMore counts what the list of the last week leaves out.
func (s *Service) skippedMore(ctx context.Context) (n int, err error) {
	err = s.DB.R.QueryRowContext(ctx, `SELECT max(count(*) - ?, 0) FROM mail_skipped WHERE at >= ?`, skippedShown, s.Now().Add(-skippedKeep).Unix()).Scan(&n)
	return n, err
}

func (s *Service) pruneSkipped(ctx context.Context) error {
	_, err := s.DB.W.ExecContext(ctx, `DELETE FROM mail_skipped WHERE at < ?`, s.Now().Add(-skippedKeep).Unix())
	return err
}
