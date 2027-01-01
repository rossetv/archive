// Package ingest turns an uploaded file into a document: it recognises the
// format by content, stores the blob, creates the document row with its
// search entry and queues the first job.
package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/stamps"
)

var (
	// ErrUnsupported means the content is not a PDF, JPEG, PNG or HEIC file.
	ErrUnsupported = errors.New("ingest: only PDF, JPEG, PNG and HEIC files are accepted")
	// ErrTooLarge means the file is over the upload size limit.
	ErrTooLarge = errors.New("ingest: file is too large")
	// ErrForbidden means the principal may not upload, or not into that collection.
	ErrForbidden = errors.New("ingest: not allowed to upload")
	// ErrNoSpace means the disk is too full to take the file.
	ErrNoSpace = files.ErrNoSpace
	// ErrOtherFile means the file is not the one the sender promised.
	ErrOtherFile = files.ErrOtherFile
	// ErrNotRecorded means the file was stored, but no document was made.
	ErrNotRecorded = errors.New("ingest: stored, but no document was made")
)

const (
	sniffLen    = 1024
	maxFilename = 255
	// recordTimeout bounds the making of a document once the database's writer is had.
	recordTimeout = 30 * time.Second
	// writerWait bounds each wait for the writer on the way there.
	writerWait = 2 * time.Minute
)

// Input describes one file to ingest.
type Input struct {
	Reader   io.Reader
	Filename string
	// Source is "upload", "email" or "claude".
	Source            string
	SourceDetail      string
	ReceivedAtAddress string
	// VerifiedFrom is the mail's From address when the mail server vouched for it.
	VerifiedFrom string
	// MailProven is set for a mail whose sender was surely proven as it came in.
	// Without it, no remembered password is tried on what the mail brings.
	MailProven bool
	// IngestKey, when set, makes the call idempotent: a repeat of the same file
	// returns the document the first call made. A different file under a used
	// key is another document.
	IngestKey string
	// Size and SHA256 (lower-case hex), when given, are what the file must be:
	// any other is refused with ErrOtherFile and not kept. Give both or neither.
	Size   int64
	SHA256 string
	// CollectionID of 0 leaves the choice to the collection rules; otherwise it
	// must be one the principal may see, and the rules do not move it.
	CollectionID int64
	// Recheck, called after the body is stored, gives the sender's rights as they are then.
	// It runs inside the document's write, so it must only read.
	Recheck func(context.Context) (authz.Principal, error)
}

// Result is the outcome of Ingest.
type Result struct {
	DocumentID int64
	// Duplicate is true when an existing document was returned and nothing new
	// was created: a copy the uploader may view or owns, the same bytes, the locked
	// PDF it was unlocked from or a PDF that differs only in its date and ID
	// stamps, or a repeated ingest key.
	Duplicate bool
	// Repeat is true when an earlier call with the same ingest key made the
	// document, as opposed to a copy being found.
	Repeat bool
	// Dropped is true when the file is a scan that was not kept, and DocumentID
	// the one kept instead.
	Dropped bool
}

// Service ingests files. All fields are required.
type Service struct {
	DB    *db.DB
	Files *files.Store
	Queue *jobs.Queue
	Now   func() time.Time
	// IndexMeta writes the document's first search row; search.IndexMeta when nil.
	IndexMeta func(ctx context.Context, tx *sql.Tx, docID int64, title, sender string, tags []string, notes string) error
}

// Ingest stores the file and creates its document, or returns the existing
// document for a repeated ingest key or a copy the principal may view or owns.
// Once the file is stored a cancelled ctx no longer stops it, and every error
// is also ErrNotRecorded, except one from running out of time on a busy
// database: sending the file again gets that one filed.
func (s *Service) Ingest(ctx context.Context, p authz.Principal, in Input) (Result, error) {
	if !p.Has(authz.Upload) {
		return Result{}, ErrForbidden
	}
	if in.CollectionID != 0 && !p.AllCollections && !slices.Contains(p.Collections, in.CollectionID) {
		return Result{}, ErrForbidden
	}
	if in.CollectionID != 0 && p.AllCollections {
		// Fast refusal before the upload is stored; create re-checks in the
		// writing transaction for a concurrent delete.
		if err := s.collectionExists(ctx, s.DB.R, in.CollectionID); err != nil {
			return Result{}, err
		}
	}
	// Not io.ReadFull: its ErrUnexpectedEOF for a short file is also what a broken-off body says.
	head, err := io.ReadAll(io.LimitReader(in.Reader, sniffLen))
	if err != nil {
		return Result{}, err
	}
	mime, ok := Sniff(head)
	if !ok {
		// Where a file was promised, another one is that before it is of a wrong kind.
		if in.SHA256 != "" {
			if err := compare(head, in); err != nil {
				return Result{}, err
			}
		}
		return Result{}, ErrUnsupported
	}

	// Marked before the file takes its place too, so that a stop in between leaves none unknown.
	sha, size, err := s.Files.PutChecked(ctx, io.MultiReader(bytes.NewReader(head), in.Reader), limits.MaxUploadBytes, in.Size, in.SHA256,
		func(sha string) error { return MarkCleanable(ctx, s.DB, sha) })
	if errors.Is(err, files.ErrTooLarge) {
		return Result{}, ErrTooLarge
	}
	if err != nil {
		return Result{}, err
	}
	// A sender that goes away once the file is in must not leave it without its document.
	res, err := s.record(ctx, p, in, mime, sha, size)
	if errors.Is(err, context.DeadlineExceeded) {
		return Result{}, fmt.Errorf("ingest: the database was too busy: %w", err)
	}
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrNotRecorded, err)
	}
	if !res.Duplicate {
		s.Queue.Wake()
	}
	return res, nil
}

// compare reads the rest of a file that will not be kept, and answers
// ErrOtherFile when it is not the one promised.
func compare(head []byte, in Input) error {
	h := sha256.New()
	_, _ = h.Write(head)
	// One byte past the promised size is enough to tell that it is longer.
	n, err := io.Copy(h, io.LimitReader(in.Reader, in.Size+1-int64(len(head))))
	if err != nil {
		return err
	}
	if int64(len(head))+n != in.Size || hex.EncodeToString(h.Sum(nil)) != in.SHA256 {
		return ErrOtherFile
	}
	return nil
}

// record makes the document of a stored file. The end of sender only ends the
// wait for the second hash.
func (s *Service) record(sender context.Context, p authz.Principal, in Input, mime, sha string, size int64) (res Result, err error) {
	ctx := context.WithoutCancel(sender)
	// Recorded before the row, so that a failure or a stop in between leaves a file the clean-up knows.
	if err := MarkCleanable(ctx, s.DB, sha); err != nil {
		return Result{}, err
	}
	name := cleanName(in.Filename)
	// Read before the writer is taken, so that a large file holds nobody up.
	var stamp string
	if mime == "application/pdf" {
		stamp = s.Stamp(sender, sha)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	limit := time.AfterFunc(writerWait, cancel)
	defer limit.Stop()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		limit.Reset(recordTimeout)
		if in.Recheck != nil {
			var err error
			if p, err = in.Recheck(ctx); err != nil {
				return err
			}
			if !p.Has(authz.Upload) || (in.CollectionID != 0 && !p.AllCollections && !slices.Contains(p.Collections, in.CollectionID)) {
				return ErrForbidden
			}
		}
		var err error
		res, err = s.create(ctx, tx, p, in, name, mime, sha, stamp, size)
		return err
	})
	// Only the limit cancels ctx, and database/sql does not always say that it did.
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%w: %w", context.DeadlineExceeded, err)
	}
	return res, err
}

// MarkCleanable records that a stored file was written here, so that the
// clean-up may remove it once nothing refers to it.
func MarkCleanable(ctx context.Context, d *db.DB, sha string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writerWait)
	defer cancel()
	_, err := d.W.ExecContext(ctx, `INSERT INTO cleanable_files (sha256, at) VALUES (?, unixepoch())
		ON CONFLICT (sha256) DO UPDATE SET at = excluded.at`, sha)
	if err != nil {
		// The clean-up leaves a file it has no mark for, so this line is what finds it again.
		slog.Error("ingest: a stored file could not be marked for the clean-up", "sha256", sha, "err", err)
	}
	return err
}

// collectionExists answers ErrForbidden for an unknown collection, the same as
// an invisible one.
func (s *Service) collectionExists(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) error {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM collections WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrForbidden
	}
	return err
}

func (s *Service) create(ctx context.Context, tx *sql.Tx, p authz.Principal, in Input, name, mime, sha, stamp string, size int64) (Result, error) {
	if in.CollectionID != 0 && p.AllCollections {
		if err := s.collectionExists(ctx, tx, in.CollectionID); err != nil {
			return Result{}, err
		}
	}
	key := in.IngestKey
	if key != "" {
		id, same, err := byKey(ctx, tx, p.UserID, key, sha)
		if err == nil && id != 0 && !same {
			key += ":" + sha
			id, _, err = byKey(ctx, tx, p.UserID, key, sha)
		}
		if err != nil || id != 0 {
			return Result{DocumentID: id, Duplicate: id != 0, Repeat: id != 0}, err
		}
	}

	vis, args := authz.Visible(p, "d", authz.Live)
	if !p.Has(authz.View) {
		vis, args = vis+" AND d.owner_id = ?", append(args, p.UserID)
	}
	// The same bytes are looked for first, kept or since unlocked, then the same PDF downloaded again.
	same := []struct{ query, value string }{
		{"SELECT d.id FROM documents d WHERE d.sha256 = ?", sha},
		{byLockedSHA, sha},
	}
	if stamp != "" && stamp != stamps.None {
		same = append(same, struct{ query, value string }{"SELECT d.id FROM documents d WHERE d.stamp_sha = ?", stamp})
	}
	for _, m := range same {
		var dup int64
		err := tx.QueryRowContext(ctx, m.query+` AND `+vis+` ORDER BY d.id LIMIT 1`,
			append([]any{m.value}, args...)...).Scan(&dup)
		if err == nil {
			return Result{DocumentID: dup, Duplicate: true}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Result{}, err
		}
	}

	// A scan that was not kept leads to the one that was, while that is here.
	var printed any
	if stamp != "" && stamp != stamps.None {
		printed = stamp
	}
	var kept int64
	err := tx.QueryRowContext(ctx, keptScan+` AND `+vis+` ORDER BY d.id LIMIT 1`, append([]any{sha, printed}, args...)...).Scan(&kept)
	if err == nil {
		return Result{DocumentID: kept, Duplicate: true, Dropped: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}

	coll, setByPerson, awaiting := in.CollectionID, classify.FieldCollection, false
	if coll == 0 {
		// Reading outside tx is safe: writes are serialised, so no rule changes meanwhile.
		rules, err := collections.Load(ctx, s.DB)
		if err != nil {
			return Result{}, err
		}
		doc := collections.Doc{ReceivedAt: in.ReceivedAtAddress, BroughtBy: p.UserID, From: in.VerifiedFrom}
		coll, setByPerson, awaiting = rules.Resolve(doc, nil), 0, len(rules.Candidates(doc)) > 0
	}
	now := s.Now().Unix()
	r, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, filename, mime, sha256, size,
			source, source_detail, received_at_address, verified_from, mail_proven, ingest_key, set_by_person, awaiting_rules, created_at, updated_at, stamp_sha)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, NULLIF(?, ''))`,
		coll, p.UserID, name, name, mime, sha, size, in.Source, in.SourceDetail, in.ReceivedAtAddress, in.VerifiedFrom, in.MailProven, key,
		int64(setByPerson), awaiting, now, now, stamp)
	if err != nil {
		return Result{}, err
	}
	id, err := r.LastInsertId()
	if err != nil {
		return Result{}, err
	}
	indexMeta := s.IndexMeta
	if indexMeta == nil {
		indexMeta = search.IndexMeta
	}
	if err := indexMeta(ctx, tx, id, name, "", nil, ""); err != nil {
		return Result{}, err
	}
	if _, err := s.Queue.Enqueue(ctx, tx, id, "extract", nil); err != nil {
		return Result{}, err
	}
	return Result{DocumentID: id}, nil
}

// CROSS JOIN keeps SQLite, which has no statistics here, from walking every live document to find the few.
const byLockedSHA = `SELECT d.id FROM unlocked_papers u CROSS JOIN documents d ON d.id = u.document_id WHERE u.locked_sha = ?`

// keptScan follows a dropped file to the scan kept instead of it, and on from
// there where that one was dropped in its turn.
const keptScan = `WITH RECURSIVE chain(id, steps) AS (
		SELECT kept_id, 1 FROM dropped_scans WHERE sha256 = ? OR stamp_sha = ?
		UNION SELECT s.kept_id, c.steps + 1 FROM chain c JOIN dropped_scans s ON s.dropped_id = c.id WHERE c.steps < 50)
	SELECT d.id FROM chain c CROSS JOIN documents d ON d.id = c.id
	WHERE NOT EXISTS (SELECT 1 FROM dropped_scans s WHERE s.dropped_id = c.id)`

// byKey returns the owner's document stored under key, or 0 when there is none,
// and whether its file is or was the one with sha.
func byKey(ctx context.Context, tx *sql.Tx, owner int64, key, sha string) (id int64, same bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT d.id, d.sha256 = ?1 OR EXISTS (SELECT 1 FROM unlocked_papers u WHERE u.document_id = d.id AND u.locked_sha = ?1)
		FROM documents d WHERE d.owner_id = ?2 AND d.ingest_key = ?3`, sha, owner, key).Scan(&id, &same)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, same, err
}

// Sniff recognises the format from the first bytes, whatever the file is named.
func Sniff(data []byte) (mime string, ok bool) {
	head := data[:min(len(data), sniffLen)]
	switch k, ok := imaging.Detect(head); {
	case !ok:
		// Some producers put a byte-order mark, blank lines or NULs before the header. Anything
		// else there makes it another file, such as a zip that holds a PDF.
		text := bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))
		if bytes.HasPrefix(bytes.TrimLeft(text, "\x00 \t\r\n\f\v"), []byte("%PDF-")) {
			return "application/pdf", true
		}
		return "", false
	case k == imaging.JPEG:
		return "image/jpeg", true
	case k == imaging.PNG:
		return "image/png", true
	default:
		return "image/heic", true
	}
}

// cleanName keeps the last path element of a client-supplied name, as one line
// of cleaned text, capped in length.
func cleanName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	// Cut before the work below, however long a name was sent.
	name = name[:min(len(name), 4*limits.MaxFileNameBytes)]
	// A line break in a file name is left out, not turned into a space.
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, name)
	name = cleantext.Line(name, maxFilename)
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// extensions lists, per document type, the endings a download may keep; the first is the one added.
var extensions = map[string][]string{
	"application/pdf": {".pdf"},
	"image/jpeg":      {".jpg", ".jpeg"},
	"image/png":       {".png"},
	"image/heic":      {".heic", ".heif"},
}

// unseen reports a rune that cannot start the name of a downloaded file.
func unseen(r rune) bool {
	return r == '.' || unicode.IsSpace(r) || unicode.In(r, unicode.Join_Control, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// DownloadName is the name a stored document of type mime is downloaded under:
// its file name, cleaned, with something before an extension of that type.
func DownloadName(name, mime string) string {
	name = cleanName(name)
	exts := extensions[mime]
	if len(exts) == 0 {
		return name
	}
	ext := path.Ext(name)
	if !slices.Contains(exts, strings.ToLower(ext)) {
		ext = ""
	}
	stem := strings.TrimLeftFunc(strings.TrimSuffix(name, ext), unseen)
	if stem == "" {
		stem = "document"
	}
	if ext == "" {
		ext = exts[0]
	}
	return stem + ext
}
