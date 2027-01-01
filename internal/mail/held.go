package mail

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/ses"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

// ErrNotFound means no held message has that id.
var ErrNotFound = errors.New("mail: held message not found")

// ErrCannotAllow means a held message gives no sender that could be trusted:
// none can be read, or the sender check did not vouch for it.
var ErrCannotAllow = errors.New("mail: sender cannot be allowed")

// ErrInfected means a held message holds a virus, so nothing can be done with it
// but discard it.
var ErrInfected = fmt.Errorf("%w: it holds a virus", ErrCannotAllow)

// ErrFiling means a held message is being filed at this moment.
var ErrFiling = errors.New("mail: held message is being filed")

// Why a message is held. Mail held before reasons were kept has none.
const (
	reasonUnknown  = "unknown"
	reasonAuth     = "auth"
	reasonNoUpload = "no_upload"
	reasonFailed   = "failed"
	// reasonVirus is mail held before the verdict was read, with a virus in it.
	reasonVirus = "virus"
	// reasonUnscanned is mail Amazon's virus check could not tell about.
	reasonUnscanned = "virus_unsure"
	// reasonNoDocument is mail that gave nothing to file.
	reasonNoDocument = "no_document"
	// reasonInPart is mail filed by hand, though not all of it.
	reasonInPart = "in_part"
)

// droppedKeep is how long a dropped message can be brought back.
const droppedKeep = 24 * time.Hour

// ErrNoUser means the user to file a held message for is unknown or disabled.
var ErrNoUser = errors.New("mail: no such user")

// Held is a message waiting for an admin.
type Held struct {
	ID         int64
	From       string
	Subject    string
	ReceivedAt time.Time
	Files      int
	Reason     string
	CanAllow   bool
	// Filed counts the documents it gave that are still in the archive, though it is still held.
	Filed int
}

// HeldFile is one attachment of a held message.
type HeldFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Allowed is what allowing a sender did.
type Allowed struct {
	// Released are the held messages that gave a document, the chosen one first.
	Released  []int64
	Documents int
	// Mails counts the released messages that gave a document.
	Mails int
	// Unverified counts the sender's messages still held because the sender
	// check did not vouch for them.
	Unverified int
	// Kept counts those still held because nothing could be filed from them, or
	// not all of it.
	Kept int
}

// heldFiling is a held message while it is filed, which may stop halfway and be
// tried again.
type heldFiling struct {
	id    int64
	filed int // documents earlier tries gave
	// read keeps the first error of reading the stored message, which the walk
	// over its parts takes for damage to the message.
	read *trackReader
}

// noteFiled keeps the count of documents a held message has given so far.
func (s *Service) noteFiled(ctx context.Context, id int64, n int) {
	// Kept even when the request has ended: the document is already there.
	if _, err := s.DB.W.ExecContext(context.WithoutCancel(ctx), `UPDATE held_mail SET filed = max(filed, ?) WHERE id = ?`, n, id); err != nil {
		slog.Warn("held mail count not kept", "held", id, "err", err)
	}
}

// The + keeps SQLite, which has no statistics here, from walking every live document for each hash.
const inArchiveSQL = `SELECT count(DISTINCT j.value) FROM json_each(?) j
	WHERE EXISTS (SELECT 1 FROM documents WHERE +trashed_at IS NULL
	AND (sha256 = j.value OR id IN (SELECT document_id FROM unlocked_papers WHERE locked_sha = j.value)))`

// inArchive is how many of the documents a held message gave are in the archive
// still, out of the filed count kept for it. A message that cannot be read now
// keeps that count.
func (s *Service) inArchive(ctx context.Context, sha string, filed int) int {
	if filed == 0 {
		return 0
	}
	list, err := s.attachmentSums(sha)
	if err != nil {
		return filed
	}
	var n int
	if err := s.DB.R.QueryRowContext(ctx, inArchiveSQL, list).Scan(&n); err != nil {
		slog.Warn("held mail count not read", "err", err)
		return filed
	}
	return min(n, filed)
}

// attachmentSums lists, as JSON, the sha256 of each attachment of the message
// stored under sha. A stored message never changes, so it is read once.
func (s *Service) attachmentSums(sha string) (string, error) {
	if list, ok := s.sums.Load(sha); ok {
		return list.(string), nil
	}
	e, read, done, err := s.openHeld(sha)
	if err != nil {
		return "", err
	}
	defer done()
	sums := []string{}
	if _, err := eachAttachment(e, func(_ attachment, r io.Reader) error {
		sum := sha256.New()
		_, _ = io.Copy(sum, r)
		sums = append(sums, hex.EncodeToString(sum.Sum(nil)))
		return nil
	}); err != nil {
		return "", err
	}
	if read.err != nil {
		return "", read.err
	}
	list, err := json.Marshal(sums)
	if err != nil {
		return "", err
	}
	s.sums.Store(sha, string(list))
	return string(list), nil
}

// partlyMark opens the part of a note that counts documents.
const partlyMark = ". Partly filed: "

func partlyFiled(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return partlyMark + "1 document is in the archive"
	}
	return partlyMark + strconv.Itoa(n) + " documents are in the archive"
}

// The outcomes of a stranger's mail that held mail cannot take: it is full, or
// only the share of the sender's domain is.
const (
	droppedFull  = "dropped: held mail is full"
	droppedShare = "dropped: share of held mail is full"
)

// leftUnfiled is the outcome of a listed sender's mail that is put away with a
// note of its own.
const leftUnfiled = "skipped: left unfiled"

// hold keeps the raw message for an admin and records the outcome in the same
// transaction, so a resumed message is not held twice. Nor is one met again
// after its folder was renumbered or the mailbox settings changed, even when an
// admin has since decided on it. Under the same folder numbering a new UID means
// a person moved it back, so it is held again.
//
// An allowed sender's mail that fails the sender check, that the virus check
// cannot tell about, or that cannot be filed, is held up to the size filing
// takes. All of held mail stays within HeldMailMaxCount messages and
// HeldMailMaxTotalBytes, and that of one domain within its share of both, save a
// listed sender's that passed the sender check.
func (s *Service) hold(ctx context.Context, raw []byte, from string, e *entity, reason string, in *inbox, uid msgUID) (string, error) {
	cfg, box, uv := in.cfg, in.box, in.uv
	// A listed sender's mail that passed the sender check is not kept out by its
	// domain's share, which anyone can use up by writing that domain in a From.
	var exempt bool
	if reason != reasonAuth {
		owner, _, err := s.owner(ctx, from)
		if err != nil {
			return "", err
		}
		exempt = owner != 0
	}
	var listed bool
	maxBytes := limits.HeldMailMaxBytes
	if len(raw) > maxBytes {
		owner, known, err := s.owner(ctx, from)
		if err != nil {
			return "", err
		}
		listed = owner != 0
		if known && (reason == reasonAuth || reason == reasonUnscanned || reason == reasonFailed) {
			maxBytes = limits.MaxUploadBytes
		}
		if !listed {
			return "dropped: too large to hold", nil
		}
	}
	atts := []HeldFile{}
	sums := []string{}
	if _, err := eachAttachment(e, func(a attachment, r io.Reader) error {
		sum := sha256.New()
		n, _ := io.Copy(sum, r)
		atts = append(atts, HeldFile{Name: a.Name, Size: n})
		sums = append(sums, hex.EncodeToString(sum.Sum(nil)))
		return nil // an undecodable part is listed with the size read so far
	}); err != nil {
		return "", err
	}
	meta, err := json.Marshal(atts)
	if err != nil {
		return "", err
	}
	hashes, err := json.Marshal(sums)
	if err != nil {
		return "", err
	}
	detail := from + "\n" + subjectOf(e.Header)
	// note says why a listed sender's mail was neither filed nor held.
	note := func(block string) error {
		filed, err := filedBefore(ctx, s.DB.R, string(hashes), box, uv, uid, detail)
		if err != nil {
			return err
		}
		s.noteSkipped(ctx, messageRef(box, uv, uid), e.Header, whyUnfiled(reason)+" and "+block+". "+resting(cfg)+partlyFiled(filed))
		return nil
	}
	if len(raw) > maxBytes {
		return leftUnfiled, note("the message is too large to hold")
	}
	// noRoom is the outcome of mail that held mail cannot take.
	noRoom := func(r room) (string, error) {
		outcome, block := droppedFull, "held mail is full"
		if !r.full {
			outcome, block = droppedShare, "the share of held mail for this sender’s domain is full"
		}
		owner, _, err := s.owner(ctx, from)
		if err != nil {
			return "", err
		}
		if owner == 0 {
			return outcome, nil
		}
		return leftUnfiled, note(block)
	}
	// Asked before the file is written, so that refused mail takes no disk.
	sum := sha256.Sum256(raw)
	room, err := heldRoom(ctx, s.DB.R, from, exempt, hex.EncodeToString(sum[:]), len(raw), box, uv)
	if err != nil {
		return "", err
	}
	if room.none() {
		return noRoom(room)
	}
	sha, size, err := s.Files.Put(ctx, bytes.NewReader(raw), int64(maxBytes))
	if err != nil {
		return "", err
	}
	if err := ingest.MarkCleanable(ctx, s.DB, sha); err != nil {
		return "", err
	}
	outcome := "held"
	now := s.Now()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		// Asked again, with nothing able to be added in between.
		if room, err = heldRoom(ctx, tx, from, exempt, sha, int(size), box, uv); err != nil || room.none() {
			return err
		}
		switch {
		case room.present || room.before:
		case room.dropped:
			// A person moved a dropped message back, so it is held again, as long as a new one.
			// What was known of its sender stays as first decided.
			var id, received int64
			if err := tx.QueryRowContext(ctx, `UPDATE held_mail SET dropped_at = NULL, reason = ?, kind = ?, expires_at = ? WHERE blob_sha256 = ? RETURNING id, received_at`,
				reason, kindOf(cfg), now.Add(limits.HeldMailTTL).Unix(), sha).Scan(&id, &received); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM mail_skipped WHERE ref = ?`, droppedRef(id, received)); err != nil {
				return err
			}
		default:
			// One that failed while being filed may have given documents already.
			filed, err := filedBefore(ctx, tx, string(hashes), box, uv, uid, detail)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at, reason, filed, kind, verified_from, mail_proven)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, from, subjectOf(e.Header), now.Unix(), sha, size, string(meta), now.Add(limits.HeldMailTTL).Unix(), reason, filed, kindOf(cfg), senderProven(cfg, e), surelyProven(cfg, e)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE mail_seen SET outcome = ?, sha256 = ? WHERE mailbox = ? AND uidvalidity = ? AND uid = ?`, outcome, sha, box, uv, uid)
		return err
	})
	if err != nil {
		return "", err
	}
	if room.none() {
		if err := s.removeUnheld(ctx, sha); err != nil {
			return "", err
		}
		return noRoom(room)
	}
	if room.before && !room.present {
		// It is moved away with nothing held, so say where it went.
		s.noteSkipped(ctx, "held-before/"+sha, e.Header, "Held before, so not held again")
	}
	return outcome, nil
}

// removeUnheld removes a file just written for mail that was then not held,
// unless something else has it.
func (s *Service) removeUnheld(ctx context.Context, sha string) error {
	used, err := store.FileInUse(ctx, s.DB.R, sha)
	if err != nil || used {
		return err
	}
	path, err := s.Files.Path(sha)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

type room struct {
	// present: held now; dropped: held and dropped; before: held once, under
	// another numbering or mailbox. Of one that is none of these, full: held mail
	// has no room for it; share: its domain's share has none.
	present, dropped, before, full, share bool
}

func (r room) none() bool { return r.full || r.share }

// heldRoom is what held mail makes of a message of size bytes from from. One
// exempt has no domain's share to stay within.
func heldRoom(ctx context.Context, q querier, from string, exempt bool, sha string, size int, box string, uv uint32) (r room, err error) {
	err = q.QueryRowContext(ctx, `SELECT coalesce(max(blob_sha256 = ?1 AND dropped_at IS NULL), 0),
		coalesce(max(blob_sha256 = ?1 AND dropped_at IS NOT NULL), 0),
		EXISTS (SELECT 1 FROM mail_seen WHERE sha256 = ?1 AND outcome = 'held' AND NOT (mailbox = ?2 AND uidvalidity = ?3))
		FROM held_mail`, sha, box, uv).Scan(&r.present, &r.dropped, &r.before)
	if err != nil || r.present || r.dropped || r.before {
		return r, err
	}
	rows, err := q.QueryContext(ctx, `SELECT from_addr, size, dropped_at IS NULL FROM held_mail`)
	if err != nil {
		return r, err
	}
	defer func() { _ = rows.Close() }()
	// A dropped message is still on disk, but no longer one of those waiting.
	domain := heldDomain(from)
	var n, ofDomain int
	var total, domainTotal int64
	for rows.Next() {
		var other string
		var bytes int64
		var waiting bool
		if err := rows.Scan(&other, &bytes, &waiting); err != nil {
			return r, err
		}
		same := heldDomain(other) == domain
		total += bytes
		if same {
			domainTotal += bytes
		}
		if waiting {
			n++
			if same {
				ofDomain++
			}
		}
	}
	r.full = n >= limits.HeldMailMaxCount || total+int64(size) > limits.HeldMailMaxTotalBytes
	r.share = !exempt && (ofDomain >= limits.HeldMailDomainMaxCount || domainTotal+int64(size) > limits.HeldMailDomainMaxBytes)
	return r, rows.Err()
}

// secondLevels are the labels under which many countries register names, as in
// example.co.uk.
var secondLevels = []string{"ac", "co", "com", "edu", "gov", "ne", "net", "or", "org"}

// heldDomain is the domain a sender's share of held mail is counted by: the name
// a person registers, so that its subdomains count with it. It is "" for a
// sender with no such name, who all share one.
func heldDomain(from string) string {
	at := strings.LastIndex(from, "@")
	if at < 0 {
		return ""
	}
	labels := strings.Split(normalDomain(from[at+1:]), ".")
	keep := 2
	if n := len(labels); n > 2 && len(labels[n-1]) == 2 && slices.Contains(secondLevels, labels[n-2]) {
		keep = 3
	}
	if len(labels) < keep || slices.Contains(labels, "") || strings.HasPrefix(labels[0], "[") {
		return ""
	}
	return strings.Join(labels[len(labels)-keep:], ".")
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// filedBefore counts the attachments a message that failed while being filed
// has given already.
func filedBefore(ctx context.Context, q querier, hashes, box string, uv uint32, uid msgUID, detail string) (n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT count(*) FROM json_each(?) j
		WHERE EXISTS (SELECT 1 FROM mail_seen WHERE mailbox = ? AND uidvalidity = ? AND uid = ? AND attempts > 0)
		AND EXISTS (SELECT 1 FROM documents WHERE (sha256 = j.value OR id IN (SELECT document_id FROM unlocked_papers WHERE locked_sha = j.value))
		AND source = 'email' AND source_detail = ?)`,
		hashes, box, uv, uid, detail).Scan(&n)
	return n, err
}

func whyUnfiled(reason string) string {
	switch reason {
	case reasonAuth:
		return "The sender check failed"
	case reasonFailed:
		return "It could not be filed after a day"
	case reasonUnscanned:
		return "Amazon’s virus check could not tell whether it is safe"
	}
	return "This person may not add files"
}

// resting says where a message is once it has been dealt with.
func resting(cfg settings.Mail) string {
	if cfg.IsSES() {
		return "It is still in the bucket"
	}
	return "It is in the " + doneFolder(cfg) + " folder"
}

// doneFolder is the mailbox folder a message is in once Archive is done with it.
func doneFolder(cfg settings.Mail) string {
	if cfg.ProcessedFolder == "" {
		return readFolder(cfg)
	}
	return cfg.ProcessedFolder
}

// kindOf is the kind held mail keeps.
func kindOf(cfg settings.Mail) string {
	if cfg.IsSES() {
		return settings.KindSES
	}
	return settings.KindIMAP
}

// asHeld is cfg as a held message of this kind is judged and filed by, whatever
// kind of inbox is in use now. cfg is the settings as saved, so that both lists
// of addresses are there to pick from.
func asHeld(cfg settings.Mail, kind string) settings.Mail {
	mailbox, amazon := cfg.ByKind()
	cfg.Kind, cfg.AcceptAddresses = kind, mailbox
	if cfg.IsSES() {
		cfg.AcceptAddresses = amazon
	}
	return cfg
}

// PruneHeld removes held messages past their expiry, noting each one in the
// skipped list and the security log. A dropped message whose undo time is over
// goes without either: dropping it was noted then.
func (s *Service) PruneHeld(ctx context.Context) error {
	now, droppedBefore := s.Now().Unix(), s.Now().Add(-droppedKeep).Unix()
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, from_addr, subject, received_at, dropped_at IS NOT NULL, filed, blob_sha256 FROM held_mail
		WHERE expires_at <= ? OR dropped_at <= ?`, now, droppedBefore)
	if err != nil {
		return err
	}
	type expired struct {
		id, received  int64
		from, subject string
		sha           string
		dropped       bool
		filed         int
	}
	var gone []expired
	for rows.Next() {
		var x expired
		if err := rows.Scan(&x.id, &x.from, &x.subject, &x.received, &x.dropped, &x.filed, &x.sha); err != nil {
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
		var n int64
		err := s.unclaimed(x.id, func() error {
			// The condition again: an undo may have come since.
			r, err := s.DB.W.ExecContext(ctx, `DELETE FROM held_mail WHERE id = ? AND (expires_at <= ? OR dropped_at <= ?)`, x.id, now, droppedBefore)
			if err == nil {
				n, _ = r.RowsAffected()
			}
			return err
		})
		if errors.Is(err, ErrFiling) {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 || x.dropped {
			continue
		}
		s.noteSkippedFrom(ctx, "held-expired/"+strconv.FormatInt(x.id, 10)+"/"+strconv.FormatInt(x.received, 10), x.from, x.subject,
			"Held mail expired after 30 days without a decision"+partlyFiled(s.inArchive(ctx, x.sha, x.filed)))
		s.sums.Delete(x.sha)
		if s.SecLog != nil {
			if err := s.SecLog.Write(ctx, seclog.HeldDropped, nil, "", map[string]any{"held": x.id, "expired": true}); err != nil {
				slog.Warn("expired held mail not logged", "held", x.id, "err", err)
			}
		}
	}
	return nil
}

// openToShow opens a held message to show what is in it. One with a virus is not
// there to be shown.
func (s *Service) openToShow(ctx context.Context, id int64) (*entity, *trackReader, func(), error) {
	var sha, kind string
	err := s.DB.R.QueryRowContext(ctx, `SELECT blob_sha256, kind FROM held_mail WHERE id = ? AND dropped_at IS NULL`, id).Scan(&sha, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	e, read, done, err := s.openHeld(sha)
	if err != nil {
		return nil, nil, nil, err
	}
	if hasVirus(kind, e) {
		done()
		return nil, nil, nil, ErrNotFound
	}
	return e, read, done, nil
}

// hasVirus reports a held message of this kind that Amazon found a virus in. It
// is asked of the stored message, which may have been held before the verdict
// was read.
func hasVirus(kind string, e *entity) bool {
	return virusReason(settings.Mail{Kind: kind}, e.Header) == reasonVirus
}

// ListHeld returns the held messages, newest first.
func (s *Service) ListHeld(ctx context.Context) ([]Held, error) {
	cfg, err := s.Settings.SavedMail(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, from_addr, subject, received_at, json_array_length(attachments), reason, blob_sha256, filed, kind
		FROM held_mail WHERE dropped_at IS NULL ORDER BY received_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Held{}
	var shas, kinds []string
	for rows.Next() {
		var h Held
		var at int64
		var sha, kind string
		if err := rows.Scan(&h.ID, &h.From, &h.Subject, &at, &h.Files, &h.Reason, &sha, &h.Filed, &kind); err != nil {
			return nil, err
		}
		h.ReceivedAt = time.Unix(at, 0).UTC()
		out, shas, kinds = append(out, h), append(shas, sha), append(kinds, kind)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Filed = s.inArchive(ctx, shas[i], out[i].Filed)
	}
	s.verdictMu.Lock()
	defer s.verdictMu.Unlock()
	// Rebuilt each time, so it holds only what is still listed. Kept in memory: a new version of the check starts afresh.
	verdicts := make(map[string]string, len(out))
	for i := range out {
		h := &out[i]
		// The stored header may say more than what the message was held for: of the
		// sender check, and of a virus in mail from Amazon.
		if kinds[i] == settings.KindSES || h.Reason != reasonAuth && cfg.RequireAuthenticated {
			key := kinds[i] + "\x00" + strconv.FormatBool(cfg.RequireAuthenticated) + "\x00" + trustedAuthserv(cfg) + "\x00" + shas[i]
			stored, known := s.verdicts[key]
			if !known {
				stored, known = s.checkStored(asHeld(cfg, kinds[i]), shas[i])
			}
			if known {
				verdicts[key] = stored
			}
			switch {
			case stored == reasonVirus:
				h.Reason = reasonVirus
			// One that cannot be read does not pass the sender check.
			case cfg.RequireAuthenticated && (!known || stored == reasonAuth):
				h.Reason = reasonAuth
			// Of mail with nothing to file there is nothing to warn about.
			case stored == reasonUnscanned && h.Reason != reasonAuth && h.Reason != reasonNoDocument:
				h.Reason = reasonUnscanned
			}
		}
		h.CanAllow = mayAllow(h.Reason, h.From)
	}
	s.verdicts = verdicts
	return out, nil
}

// mayAllow reports whether a held message's sender can go on the allow-list. A
// forged "*@domain" sender must not allow the whole domain.
func mayAllow(reason, from string) bool {
	return reason != reasonAuth && reason != reasonVirus && from != "" && !strings.Contains(from, "*")
}

// holdReason is why a message is held: a virus comes first, then a failed sender
// check, then a virus check that could not tell, and that before whatever else
// holds it.
func holdReason(cfg settings.Mail, e *entity, otherwise string) string {
	virus := virusReason(cfg, e.Header)
	switch {
	case virus == reasonVirus:
		return virus
	case forged(cfg, e):
		return reasonAuth
	case virus != "":
		return virus
	}
	return otherwise
}

// forged reports a message that fails the sender check, where that is asked for.
func forged(cfg settings.Mail, e *entity) bool {
	return cfg.RequireAuthenticated && !vouched(cfg, e, fromAddress(e.Header))
}

// virusReason is why Amazon's virus check keeps a message from being filed
// unasked, or "". Only Amazon writes the verdict, so a mailbox's mail has none.
func virusReason(cfg settings.Mail, h message.Header) string {
	if !cfg.IsSES() {
		return ""
	}
	switch ses.ReadVirus(h) {
	case ses.VirusFound:
		return reasonVirus
	case ses.VirusUnsure:
		return reasonUnscanned
	}
	return ""
}

// heldVerified applies the sender check to a stored message. A message that
// cannot be read does not pass.
func (s *Service) heldVerified(cfg settings.Mail, sha string) bool {
	if !cfg.RequireAuthenticated {
		return true
	}
	reason, read := s.checkStored(cfg, sha)
	return read && reason != reasonAuth
}

// checkStored reads a stored message only as far as its header, and gives what
// that holds it for, or "". read is false when it could not be read, which says
// nothing lasting about it.
func (s *Service) checkStored(cfg settings.Mail, sha string) (reason string, read bool) {
	e, _, done, err := s.openHeld(sha)
	if err != nil {
		return "", false
	}
	defer done()
	return holdReason(cfg, e, ""), true
}

// HeldFiles lists the attachments of a held message.
func (s *Service) HeldFiles(ctx context.Context, id int64) ([]HeldFile, error) {
	var meta string
	err := s.DB.R.QueryRowContext(ctx, `SELECT attachments FROM held_mail WHERE id = ? AND dropped_at IS NULL`, id).Scan(&meta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := []HeldFile{}
	return out, json.Unmarshal([]byte(meta), &out)
}

// HeldAttachment returns attachment n of a held message, counted from 0 in the
// order HeldFiles lists them. The bytes are a stranger's and unchecked.
func (s *Service) HeldAttachment(ctx context.Context, id int64, n int) ([]byte, error) {
	e, read, done, err := s.openToShow(ctx, id)
	if errors.Is(err, ErrUnreadable) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer done()
	var data []byte
	i, found := 0, errors.New("found")
	_, err = eachAttachment(e, func(_ attachment, r io.Reader) error {
		if i++; i-1 != n {
			return nil
		}
		// A part that breaks off is previewed as far as it goes.
		data, _ = io.ReadAll(io.LimitReader(r, limits.MaxUploadBytes))
		return found
	})
	switch {
	case read.err != nil:
		return nil, read.err
	case errors.Is(err, found):
		return data, nil
	case err != nil:
		return nil, err
	}
	return nil, ErrNotFound
}

// AcceptHeld files the held message as userID and removes it from the held
// list. It returns the number of documents the message gave, and whether it is
// still held, since it gave none or not all of it was filed. A repeat makes no
// second document, and files more of a message filed in part.
func (s *Service) AcceptHeld(ctx context.Context, id, userID int64) (n int, kept bool, err error) {
	a, err := s.acceptHeld(ctx, id, userID, false)
	return a.Documents, a.Kept > 0, err
}

// AllowHeld files the held message as userID like AcceptHeld, and adds its
// sender to the allow-list for that user, so later mail from them is filed
// without being held. What else is held from that sender is filed too, if it
// passes the check their later mail will have to pass; the rest stays held. It
// refuses with ErrCannotAllow a message whose sender cannot be trusted.
func (s *Service) AllowHeld(ctx context.Context, id, userID int64) (Allowed, error) {
	return s.acceptHeld(ctx, id, userID, true)
}

func (s *Service) acceptHeld(ctx context.Context, id, userID int64, allow bool) (Allowed, error) {
	var a Allowed
	free, err := s.heavy(ctx)
	if err != nil {
		return a, err
	}
	defer free()
	release, err := s.claim(ctx, id)
	if err != nil {
		return a, err
	}
	defer release()
	var sha, from, reason, kind string
	var proven sql.NullString
	var sure bool
	held := &heldFiling{id: id}
	if err := s.DB.R.QueryRowContext(ctx, `SELECT blob_sha256, from_addr, reason, filed, kind, verified_from, mail_proven FROM held_mail WHERE id = ?`, id).Scan(&sha, &from, &reason, &held.filed, &kind, &proven, &sure); err != nil {
		return a, err
	}
	p, err := s.principal(ctx, userID)
	if err != nil {
		return a, err
	}
	e, read, done, err := s.openHeld(sha)
	held.read = read
	unreadable := errors.Is(err, ErrUnreadable)
	if err != nil && !unreadable {
		return a, err
	}
	if !unreadable {
		defer done()
	}
	cfg, err := s.Settings.SavedMail(ctx)
	if err != nil {
		return a, err
	}
	in := asHeld(cfg, kind)
	infected := !unreadable && hasVirus(kind, e)
	if allow && infected {
		return a, ErrInfected
	}
	if allow && (!mayAllow(reason, from) || !s.heldVerified(in, sha)) {
		return a, ErrCannotAllow
	}
	n := 0
	var listed []letter.File
	if !unreadable && !infected {
		if n, listed, err = s.file(ctx, p, e, in, proofHeld(in, e, proven, sure), "held/"+sha, held); err != nil {
			return a, err
		}
	}
	if allow {
		if _, err := s.DB.W.ExecContext(ctx, `INSERT OR REPLACE INTO mail_senders (address, user_id) VALUES (?, ?)`, strings.ToLower(from), userID); err != nil {
			return a, err
		}
	}
	a.Documents = n
	if n > 0 {
		a.Released, a.Mails = []int64{id}, 1
	}
	switch {
	case infected:
		a.Kept = 1
		s.keepHeld(ctx, id, reasonVirus)
	case leftOut(listed):
		a.Kept = 1
		s.keepHeld(ctx, id, reasonInPart)
	case n > 0:
		if err := s.removeHeld(ctx, id); err != nil {
			return a, err
		}
	default:
		a.Kept = 1
		s.keepHeld(ctx, id, reasonNoDocument)
	}
	if allow {
		s.fileHeldFrom(ctx, p, cfg, from, id, &a)
	}
	return a, nil
}

// claim takes a held message to file it: until release, it cannot be dropped,
// pruned or filed again. Claims live in memory, so a restart leaves none.
func (s *Service) claim(ctx context.Context, id int64) (release func(), err error) {
	err = s.unclaimed(id, func() error {
		var one int
		err := s.DB.R.QueryRowContext(ctx, `SELECT 1 FROM held_mail WHERE id = ? AND dropped_at IS NULL`, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if s.filing == nil {
			s.filing = map[int64]bool{}
		}
		s.filing[id] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func() {
		s.filingMu.Lock()
		defer s.filingMu.Unlock()
		delete(s.filing, id)
	}, nil
}

// unclaimed runs a change to a held message, unless it is being filed. No claim
// can be taken while the change runs.
func (s *Service) unclaimed(id int64, change func() error) error {
	s.filingMu.Lock()
	defer s.filingMu.Unlock()
	if s.filing[id] {
		return ErrFiling
	}
	return change()
}

// keepHeld says why a message stays held after filing it. A failed sender check
// stays the reason.
func (s *Service) keepHeld(ctx context.Context, id int64, why string) {
	if _, err := s.DB.W.ExecContext(ctx, `UPDATE held_mail SET reason = ? WHERE id = ? AND reason <> ?`, why, id, reasonAuth); err != nil {
		slog.Warn("held mail reason not kept", "held", id, "err", err)
	}
}

// fileHeldFrom files what else is held from a newly allowed sender and passes
// the sender check. The rest stays held, and a says how much of it and why.
func (s *Service) fileHeldFrom(ctx context.Context, p authz.Principal, cfg settings.Mail, from string, chosen int64, a *Allowed) {
	ids, err := s.heldFrom(ctx, from)
	if err != nil {
		slog.Warn("held mail not listed", "err", err)
		return
	}
	for _, id := range ids {
		if id != chosen {
			s.fileAllowed(ctx, p, cfg, from, id, a)
		}
	}
}

func (s *Service) heldFrom(ctx context.Context, from string) ([]int64, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id FROM held_mail WHERE from_addr = ? COLLATE NOCASE AND dropped_at IS NULL ORDER BY id`, from)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// proofHeld is the proof of a held message. One held before its sender was kept has from unset.
func proofHeld(cfg settings.Mail, e *entity, from sql.NullString, sure bool) proof {
	if !from.Valid {
		from.String = senderProven(cfg, e)
	}
	return proof{from.String, sure}
}

func (s *Service) fileAllowed(ctx context.Context, p authz.Principal, cfg settings.Mail, from string, id int64, a *Allowed) {
	release, err := s.claim(ctx, id)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrFiling) {
		return // no longer waiting
	}
	if err != nil {
		slog.Warn("held mail not filed", "held", id, "err", err)
		return
	}
	defer release()
	var sha, reason, kind string
	var proven sql.NullString
	var sure bool
	held := &heldFiling{id: id}
	err = s.DB.R.QueryRowContext(ctx, `SELECT blob_sha256, reason, filed, kind, verified_from, mail_proven FROM held_mail WHERE id = ?`, id).Scan(&sha, &reason, &held.filed, &kind, &proven, &sure)
	cfg = asHeld(cfg, kind)
	n := 0
	var listed []letter.File
	if err == nil {
		var e *entity
		var done func()
		if e, held.read, done, err = s.openHeld(sha); err == nil {
			defer done()
			if !strings.EqualFold(fromAddress(e.Header), from) {
				return
			}
			if holdReason(cfg, e, reason) == reasonAuth {
				a.Unverified++
				return
			}
			// Filing mail the virus check did not pass is a decision of its own.
			if r := virusReason(cfg, e.Header); r != "" {
				a.Kept++
				s.keepHeld(ctx, id, r)
				return
			}
			n, listed, err = s.file(ctx, p, e, cfg, proofHeld(cfg, e, proven, sure), "held/"+sha, held)
		}
	}
	a.Documents += n
	if n > 0 {
		a.Mails++
	}
	if err == nil && n > 0 && !leftOut(listed) {
		if err := s.removeHeld(ctx, id); err != nil {
			slog.Warn("filed held mail not removed", "held", id, "err", err)
			return
		}
		a.Released = append(a.Released, id)
		return
	}
	a.Kept++
	why := reasonNoDocument
	if leftOut(listed) {
		why = reasonInPart
		if n > 0 {
			a.Released = append(a.Released, id)
		}
	}
	if err != nil {
		slog.Warn("held mail not filed", "held", id, "err", err)
		why = reasonFailed
	}
	s.keepHeld(ctx, id, why)
}

// ErrUnreadable means the stored file of a held message is not a message that
// can be read.
var ErrUnreadable = errors.New("mail: stored message cannot be read")

// openHeld reads a stored message part by part from its file, so that a large
// one is never whole in memory. done closes it. read.err is set once the file
// cannot be read, whatever the parts then look like.
func (s *Service) openHeld(sha string) (e *entity, read *trackReader, done func(), err error) {
	f, err := s.Files.Open(sha)
	if err != nil {
		return nil, nil, nil, err
	}
	read = &trackReader{r: f}
	if s.stored != nil {
		read.r = s.stored(f)
	}
	e, err = readFrom(read)
	if read.err != nil || err != nil {
		_ = f.Close()
		if read.err != nil {
			return nil, nil, nil, read.err
		}
		return nil, nil, nil, ErrUnreadable
	}
	return e, read, func() { _ = f.Close() }, nil
}

// heavy takes the heavy slot, so that held mail filed or previewed at once does
// not add up in memory.
func (s *Service) heavy(ctx context.Context) (free func(), err error) {
	if s.Heavy == nil {
		return func() {}, nil
	}
	if err := s.Heavy.Acquire(ctx); err != nil {
		return nil, err
	}
	return s.Heavy.Release, nil
}

// DropHeld discards a held message for user by, noting it in the skipped list.
// UndropHeld brings it back until PruneHeld deletes it. It refuses with
// ErrFiling one that is being filed.
func (s *Service) DropHeld(ctx context.Context, id, by int64) error {
	var from, subject, name, sha string
	var received int64
	var filed int
	err := s.unclaimed(id, func() error {
		return s.DB.W.QueryRowContext(ctx, `UPDATE held_mail SET dropped_at = ? WHERE id = ? AND dropped_at IS NULL
			RETURNING from_addr, subject, received_at, filed, blob_sha256`, s.Now().Unix(), id).Scan(&from, &subject, &received, &filed, &sha)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	outcome := "Discarded"
	if err := s.DB.R.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, by).Scan(&name); err == nil && name != "" {
		outcome += " by " + name
	}
	s.noteSkippedFrom(ctx, droppedRef(id, received), from, subject, outcome+partlyFiled(s.inArchive(ctx, sha, filed)))
	s.sums.Delete(sha) // read again if the drop is undone
	return nil
}

// UndropHeld puts a dropped message back on the held list.
func (s *Service) UndropHeld(ctx context.Context, id int64) error {
	var received int64
	err := s.DB.W.QueryRowContext(ctx, `UPDATE held_mail SET dropped_at = NULL WHERE id = ? AND dropped_at > ? AND expires_at > ?
		RETURNING received_at`, id, s.Now().Add(-droppedKeep).Unix(), s.Now().Unix()).Scan(&received)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	_, err = s.DB.W.ExecContext(ctx, `DELETE FROM mail_skipped WHERE ref = ?`, droppedRef(id, received))
	return err
}

// droppedRef names a drop in the skipped list; the time tells apart two
// messages that had the same id one after the other.
func droppedRef(id, received int64) string {
	return "held-dropped/" + strconv.FormatInt(id, 10) + "/" + strconv.FormatInt(received, 10)
}

// removeHeld deletes a held message that has been filed.
func (s *Service) removeHeld(ctx context.Context, id int64) error {
	var sha string
	err := s.DB.W.QueryRowContext(ctx, `DELETE FROM held_mail WHERE id = ? RETURNING blob_sha256`, id).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	s.sums.Delete(sha)
	return nil
}
