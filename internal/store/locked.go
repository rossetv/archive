package store

import (
	"context"

	"github.com/rossetv/archive/internal/authz"
)

// ReasonLocked is the reason of a PDF that waits for its password.
const ReasonLocked = "Password protected"

// Locked is a condition true of a live PDF that waits for its password. alias is
// the table alias of documents, and is spliced into the SQL.
func Locked(alias string) string {
	return "(" + alias + ".trashed_at IS NULL AND " + alias + ".mime = 'application/pdf' AND " +
		alias + ".status = 'needs_look' AND " + alias + ".reason = '" + ReasonLocked + "')"
}

// filedLocked is true of a PDF (alias d) that waited for its password when somebody
// filed it as it is, and whose file is still that one. What was accepted stands in the
// history. Only reading the file again can find otherwise: filing it again does not open it.
const filedLocked = `(d.status = 'ready' AND d.pages = 0 AND d.mime = 'application/pdf' AND EXISTS (SELECT 1 FROM history h
	WHERE h.document_id = d.id AND h.field = 'confirmed' AND h.old ->> '$.reason' = '` + ReasonLocked + `'
	AND NOT EXISTS (SELECT 1 FROM history r WHERE r.document_id = d.id AND r.field = 'reread' AND r.id > h.id))
	AND NOT EXISTS (SELECT 1 FROM unlocked_papers u WHERE u.document_id = d.id))`

// Without ANALYZE, SQLite would read every live document through documents_added.
var lockedSQL = "SELECT d.id FROM documents d INDEXED BY documents_status WHERE " + Locked("d")

// LockedPapers are the locked papers p may edit, oldest first.
func (s *Store) LockedPapers(ctx context.Context, p authz.Principal) ([]int64, error) {
	if err := need(p, authz.Edit); err != nil {
		return nil, err
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	ids := []int64{}
	err := s.each(ctx, lockedSQL+" AND "+vis+" ORDER BY d.created_at, d.id", args,
		func(scan func(...any) error) error {
			var id int64
			err := scan(&id)
			ids = append(ids, id)
			return err
		})
	return ids, err
}
