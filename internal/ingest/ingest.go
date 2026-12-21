// Package ingest turns an uploaded file into a document: it recognises the
// format by content, stores the blob, creates the document row with its
// search entry and queues the first job.
package ingest

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/search"
)

var (
	// ErrUnsupported means the content is not a PDF, JPEG, PNG or HEIC file.
	ErrUnsupported = errors.New("ingest: only PDF, JPEG, PNG and HEIC files are accepted")
	// ErrTooLarge means the file is over the upload size limit.
	ErrTooLarge = errors.New("ingest: file is too large")
	// ErrForbidden means the principal may not upload, or not into that collection.
	ErrForbidden = errors.New("ingest: not allowed to upload")
)

const (
	sniffLen    = 1024
	maxFilename = 255
)

// Input describes one file to ingest.
type Input struct {
	Reader   io.Reader
	Filename string
	// Source is "upload", "email" or "claude".
	Source            string
	SourceDetail      string
	ReceivedAtAddress string
	// IngestKey, when set, makes the call idempotent: a repeat returns the
	// document the first call made.
	IngestKey string
	// CollectionID of 0 means the default collection; otherwise it must be one
	// the principal may see.
	CollectionID int64
}

// Result is the outcome of Ingest.
type Result struct {
	DocumentID int64
	// Duplicate is true when an existing document was returned and nothing new
	// was created: an exact copy the uploader can see, or a repeated ingest key.
	Duplicate bool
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
// document for a repeated ingest key or an exact copy in the principal's scope.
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
	if in.IngestKey != "" {
		if id, err := s.byKey(ctx, p.UserID, in.IngestKey); err != nil || id != 0 {
			return Result{DocumentID: id, Duplicate: id != 0}, err
		}
	}

	head := make([]byte, sniffLen)
	n, err := io.ReadFull(in.Reader, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return Result{}, err
	}
	head = head[:n]
	mime, ok := sniff(head)
	if !ok {
		return Result{}, ErrUnsupported
	}

	sha, size, err := s.Files.Put(ctx, io.MultiReader(bytes.NewReader(head), in.Reader), limits.MaxUploadBytes)
	if errors.Is(err, files.ErrTooLarge) {
		return Result{}, ErrTooLarge
	}
	if err != nil {
		return Result{}, err
	}

	var res Result
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		res, err = s.create(ctx, tx, p, in, mime, sha, size)
		return err
	})
	if err != nil {
		return Result{}, err
	}
	if !res.Duplicate {
		s.Queue.Wake()
	}
	return res, nil
}

func (s *Service) byKey(ctx context.Context, owner int64, key string) (int64, error) {
	var id int64
	err := s.DB.R.QueryRowContext(ctx, `SELECT id FROM documents WHERE owner_id = ? AND ingest_key = ?`, owner, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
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

func (s *Service) create(ctx context.Context, tx *sql.Tx, p authz.Principal, in Input, mime, sha string, size int64) (Result, error) {
	if in.CollectionID != 0 && p.AllCollections {
		if err := s.collectionExists(ctx, tx, in.CollectionID); err != nil {
			return Result{}, err
		}
	}
	if in.IngestKey != "" {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM documents WHERE owner_id = ? AND ingest_key = ?`, p.UserID, in.IngestKey).Scan(&id)
		if err == nil {
			return Result{DocumentID: id, Duplicate: true}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Result{}, err
		}
	}

	vis, args := authz.Visible(p, "d", authz.Live)
	var dup int64
	err := tx.QueryRowContext(ctx, `SELECT d.id FROM documents d WHERE d.sha256 = ? AND `+vis+` ORDER BY d.id LIMIT 1`,
		append([]any{sha}, args...)...).Scan(&dup)
	if err == nil {
		return Result{DocumentID: dup, Duplicate: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}

	coll := in.CollectionID
	if coll == 0 {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM collections WHERE is_default = 1`).Scan(&coll); err != nil {
			return Result{}, fmt.Errorf("default collection: %w", err)
		}
	}
	name := cleanName(in.Filename)
	now := s.Now().Unix()
	var key any
	if in.IngestKey != "" {
		key = in.IngestKey
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, filename, mime, sha256, size,
			source, source_detail, received_at_address, ingest_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		coll, p.UserID, name, name, mime, sha, size, in.Source, in.SourceDetail, in.ReceivedAtAddress, key, now, now)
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

// sniff recognises the format from the first bytes, whatever the file is named.
func sniff(head []byte) (mime string, ok bool) {
	if bytes.HasPrefix(head, []byte("%PDF-")) {
		return "application/pdf", true
	}
	switch k, ok := imaging.Detect(head); {
	case !ok:
		return "", false
	case k == imaging.JPEG:
		return "image/jpeg", true
	case k == imaging.PNG:
		return "image/png", true
	default:
		return "image/heic", true
	}
}

// cleanName keeps the last path element of a client-supplied name, as valid
// UTF-8 without control characters, capped in length.
func cleanName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	name = path.Base(name)
	if name == "." || name == "/" {
		name = ""
	}
	name = strings.ToValidUTF8(name, "")
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	for utf8.RuneCountInString(name) > maxFilename {
		_, w := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-w]
	}
	return strings.TrimSpace(name)
}
