package taxonomy

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
)

// Actions of a Change.
const (
	ActionRename = "rename"
	ActionMerge  = "merge"
	ActionDelete = "delete"
	ActionUndo   = "undo"
	ActionSplit  = "split" // an ID went to an account of its own; merging the two is the way back
)

// Change is one recorded change to a list. Kind is the attribute's key. NewName
// is empty for a delete; an undo carries the names of the change it took back, a
// split that of the account made of it.
// An account is named by its own name, else an ID.
type Change struct {
	Batch            string
	At               time.Time
	UserID           int64
	Who              string
	ViaClaude        bool
	Kind, Action     string
	OldName, NewName string
	Documents        int
	Undone           bool // nothing of it is left to undo
}

// Undone is what an undo did. Restored documents were put back; Skipped ones
// had changed since or are gone; OutOfReach ones wait for someone who sees them.
// To somebody who cannot see the Trash, none of the counts holds what is in it.
type Undone struct {
	Change                        Change
	Restored, Skipped, OutOfReach int
	AlreadyUndone                 bool
}

// touched is what an undo's counts are made of.
type touched struct {
	restored, skipped []int64
	trashedOutOfReach int
}

// hideTrash takes out of out what only the Trash tells, for p who cannot see it.
func hideTrash(ctx context.Context, tx *sql.Tx, p authz.Principal, out *Undone, t touched) error {
	seen, args := seenScope(p, "d")
	count := func(ids []int64) (n int, err error) {
		list, err := json.Marshal(ids)
		if err != nil {
			return 0, err
		}
		err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE d.id IN (SELECT value FROM json_each(?)) AND "+seen, //nolint:gosec // the condition is fixed text
			append([]any{string(list)}, args...)...).Scan(&n)
		return n, err
	}
	var err error
	if out.Restored, err = count(t.restored); err != nil {
		return err
	}
	if out.Skipped, err = count(t.skipped); err != nil {
		return err
	}
	out.OutOfReach -= t.trashedOutOfReach
	// It counts the documents then in the Trash too.
	out.Change.Documents = 0
	return nil
}

// ErrNotUndoable is returned for the record of an undo.
var ErrNotUndoable = errors.New("an undo cannot be undone")

// LaterChangeError refuses an undo while a later change to the value stands.
// Later is the one to undo first; its names are empty when the caller may not
// hear them.
type LaterChangeError struct{ Later Change }

func (e *LaterChangeError) Error() string { return "undo the later change first" }

// NameTakenError refuses undoing a rename whose old name another value has.
type NameTakenError struct{ Name string }

func (e *NameTakenError) Error() string { return "the old name is taken by another value" }

// DeletedError refuses undoing a change to a value of a deleted attribute.
type DeletedError struct{ Name string }

func (e *DeletedError) Error() string { return "the attribute is deleted" }

// Text is what a person is told.
func (e *DeletedError) Text() string {
	return fmt.Sprintf("“%s” is deleted. Bring it back in Activity first.", e.Name)
}

// entry is a row of value_changes.
type entry struct {
	Change
	id, oldID, newID int64
	undoneAt         sql.NullInt64
}

const selectChange = `SELECT c.id, c.batch, c.at, COALESCE(c.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''), c.via_claude,
	c.kind, IIF(c.extra ->> 'split', 'split', c.action), c.old_id, c.old_name, COALESCE(c.new_id, 0), COALESCE(c.new_name, ''), c.documents, c.undone_at,
	c.undone_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM history h WHERE h.batch = c.batch AND h.undone_at IS NULL)
	FROM value_changes c LEFT JOIN users u ON u.id = c.user_id `

func scanChange(row interface{ Scan(...any) error }) (entry, error) {
	var e entry
	var at int64
	err := row.Scan(&e.id, &e.Batch, &at, &e.UserID, &e.Who, &e.ViaClaude,
		&e.Kind, &e.Action, &e.oldID, &e.OldName, &e.newID, &e.NewName, &e.Documents, &e.undoneAt, &e.Undone)
	e.At = time.Unix(at, 0)
	return e, err
}

// Changes lists the recorded changes, newest first, all of them or Claude's.
// Unless p sees everything, only those p made. limit <= 0 means no limit.
func (s *Service) Changes(ctx context.Context, p authz.Principal, claudeOnly bool, limit int) ([]Change, error) {
	return s.changes(ctx, p, `(c.via_claude = 1 OR NOT ?)`, claudeOnly, limit)
}

// ListedChanges is what a person reads: Claude's changes, or those a person made
// in Settings, without the records of undos, as the change taken back says it was.
func (s *Service) ListedChanges(ctx context.Context, p authz.Principal, claude bool, limit int) ([]Change, error) {
	return s.changes(ctx, p, `c.via_claude = ? AND (c.action <> 'undo' OR IFNULL(c.extra ->> 'split', 0))`, claude, limit)
}

func (s *Service) changes(ctx context.Context, p authz.Principal, which string, arg any, limit int) ([]Change, error) {
	if !p.Admin() {
		return nil, ErrForbidden
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.DB.R.QueryContext(ctx, selectChange+`WHERE (? OR c.user_id = ?) AND `+which+` ORDER BY c.id DESC LIMIT ?`, //nolint:gosec // conditions are fixed text
		seesEverything(p), p.UserID, arg, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var entries []entry
	for rows.Next() {
		e, err := scanChange(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	tell := s.teller(ctx, s.DB.R, p)
	out := []Change{}
	for _, e := range entries {
		c, err := tell(e)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// teller gives a change as p is to be told of it: somebody else's names no
// account that p does not know.
func (s *Service) teller(ctx context.Context, q reader, p authz.Principal) func(entry) (Change, error) {
	known := map[string]map[int64]store.Account{}
	kinds := map[string]kindInfo{}
	return func(e entry) (Change, error) {
		c := e.Change
		if c.UserID == p.UserID || seesEverything(p) && SeesTrash(p) {
			return c, nil
		}
		var err error
		k, ok := kinds[c.Kind]
		if !ok {
			if k, err = find(ctx, q, c.Kind); err != nil {
				return c, err
			}
			kinds[c.Kind] = k
		}
		if !k.account() {
			return c, nil
		}
		// Somebody who does not view every collection is listed no change of
		// another's, so is told no name by undoing one.
		accounts, ok := known[c.Kind]
		// Read as last committed, not through q: in an undo of several that is what p was shown.
		if !ok && seesEverything(p) {
			if accounts, err = s.accounts(ctx, p, k); err != nil {
				return c, err
			}
			known[c.Kind] = accounts
		}
		if _, ok := accounts[e.oldID]; !ok {
			c.OldName = ""
		}
		if _, ok := accounts[e.newID]; !ok {
			c.NewName = ""
		}
		return c, nil
	}
}

// CountByClaude counts the changes, undos included, that Claude has made for
// the user since the given time.
func (s *Service) CountByClaude(ctx context.Context, userID int64, since time.Time) (int, error) {
	var n int
	err := s.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM value_changes WHERE user_id = ? AND via_claude = 1 AND at >= ?`,
		userID, since.Unix()).Scan(&n)
	return n, err
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// record writes c, made by p, inside the change's own transaction. newID and
// c.NewName are unset for a delete.
func (s *Service) record(ctx context.Context, tx *sql.Tx, p authz.Principal, c Change, oldID, newID int64, ex extra) error {
	var user, to, toName, more any
	if p.UserID != 0 {
		user = p.UserID
	}
	if newID != 0 {
		to, toName = newID, c.NewName
	}
	b, err := json.Marshal(ex)
	if err != nil {
		return err
	}
	if string(b) != "{}" {
		more = string(b)
	}
	action := c.Action
	if ex.Split {
		// The table knows no split. Like an undo, it is nothing to undo and no undo waits for it.
		action = ActionUndo
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents, extra)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.Batch, s.now().Unix(), user, p.ViaClaude, c.Kind, action, oldID, c.OldName, to, toName, c.Documents, more)
	return err
}

// readExtra is what the change kept for its undo; one made before changes kept
// anything has none.
func readExtra(ctx context.Context, tx *sql.Tx, id int64) (extra, error) {
	var ex extra
	var raw sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT extra FROM value_changes WHERE id = ?`, id).Scan(&raw); err != nil || !raw.Valid {
		return ex, err
	}
	err := json.Unmarshal([]byte(raw.String), &ex)
	return ex, err
}

// Undo takes back the change recorded under batch, in one transaction. It
// refuses with store.ErrNotFound a change p has no reach into, with a
// DeletedError one of a deleted attribute, and with a LaterChangeError or
// NameTakenError one that cannot be taken back as things stand. Undoing it again
// changes nothing, unless documents were out of reach.
func (s *Service) Undo(ctx context.Context, p authz.Principal, batch string) (Undone, error) {
	if !p.Admin() {
		return Undone{}, ErrForbidden
	}
	var out Undone
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		out, err = s.UndoIn(ctx, tx, p, batch)
		return err
	})
	if err != nil {
		return Undone{}, err
	}
	return out, nil
}

// UndoIn is Undo in a transaction already open. Nothing is left to run after the
// commit.
func (s *Service) UndoIn(ctx context.Context, tx *sql.Tx, p authz.Principal, batch string) (Undone, error) {
	if !p.Admin() {
		return Undone{}, ErrForbidden
	}
	var t touched
	out, err := s.undo(ctx, tx, p, batch, &t)
	if err == nil && !SeesTrash(p) {
		err = hideTrash(ctx, tx, p, &out, t)
	}
	if err != nil {
		return Undone{}, err
	}
	return out, nil
}

func (s *Service) undo(ctx context.Context, tx *sql.Tx, p authz.Principal, batch string, t *touched) (Undone, error) {
	var out Undone
	c, err := scanChange(tx.QueryRowContext(ctx, selectChange+`WHERE c.batch = ?`, batch))
	if errors.Is(err, sql.ErrNoRows) {
		return out, store.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	k, err := find(ctx, tx, c.Kind)
	if err != nil {
		return out, err
	}
	own := p.UserID != 0 && c.UserID == p.UserID
	if (c.Action == ActionUndo || c.Action == ActionSplit || c.Undone) && !seesEverything(p) && !own {
		return out, store.ErrNotFound
	}
	if c.Action == ActionUndo {
		return out, ErrNotUndoable
	}
	if c.Action == ActionSplit {
		return out, fmt.Errorf("%w: merge the two accounts to go back", store.ErrInvalid)
	}
	tell := s.teller(ctx, tx, p)
	if out.Change, err = tell(c); err != nil {
		return out, err
	}
	if c.Undone {
		out.AlreadyUndone = true
		return out, nil
	}
	if k.DeletedAt != 0 {
		return out, &DeletedError{k.Name}
	}
	later, err := laterChanges(ctx, tx, c.Kind, c.id)
	if err != nil {
		return out, err
	}
	if err := blocked(p, k, c, later, nil, tell); err != nil {
		return out, err
	}
	ex, err := readExtra(ctx, tx, c.id)
	if err != nil {
		return out, err
	}
	undoBatch := store.NewBatch()
	var changed bool
	if c.Action == ActionRename {
		t.restored, err = s.undoRename(ctx, tx, p, k, c, ex, undoBatch)
		out.Restored, changed = len(t.restored), true
	} else {
		changed, err = s.undoRemoval(ctx, tx, p, k, c, ex, &out, t)
	}
	if err != nil || !changed {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE value_changes SET undone_at = COALESCE(undone_at, ?) WHERE id = ?`, s.now().Unix(), c.id); err != nil {
		return out, err
	}
	out.Change.Undone = out.OutOfReach == 0
	// A later run that only found more documents out of reach or changed is no change.
	if c.undoneAt.Valid && out.Restored == 0 {
		return out, nil
	}
	var newID int64
	if c.NewName != "" {
		newID = c.oldID
	}
	rec := Change{Batch: undoBatch, Kind: c.Kind, Action: ActionUndo, OldName: c.OldName, NewName: c.NewName, Documents: out.Restored}
	return out, s.record(ctx, tx, p, rec, c.oldID, newID, extra{})
}

// What Undoable says of a change that cannot be undone.
const (
	whyLater = "Changed again later"
	whyNever = "Can't be undone"
)

// Undoable gives each batch the reason its change cannot be undone now, "" where
// it can. Who is asking is not looked at: Undo still refuses what they may not do.
func (s *Service) Undoable(ctx context.Context, q reader, batches []string) (map[string]string, error) {
	return s.undoable(ctx, q, batches, false, nil)
}

// UndoableTogether is Undoable for changes to be undone in one go, newest first:
// one does not wait for a later one that is among them and can be undone.
func (s *Service) UndoableTogether(ctx context.Context, q reader, batches []string) (map[string]string, error) {
	return s.undoable(ctx, q, batches, true, nil)
}

// UndoableBringing is UndoableTogether for a group that also brings back the
// deleted attributes with the keys in back, before it comes to their values.
func (s *Service) UndoableBringing(ctx context.Context, q reader, batches, back []string) (map[string]string, error) {
	return s.undoable(ctx, q, batches, true, back)
}

// undoing is what the changes judged so far will have done to one list once undone.
type undoing struct {
	// names are those values will have again, by id.
	names map[int64]string
	// now is the value a removed one comes back as, where that is another.
	now map[int64]int64
}

func (u undoing) value(id int64) int64 { return cmp.Or(u.now[id], id) }

// named is the value, other than except, that will have the name, or 0.
func (u undoing) named(ctx context.Context, q reader, k kindInfo, name string, except int64) (int64, error) {
	for id, has := range u.names {
		if id != except && sameName(has, name) {
			return id, nil
		}
	}
	id, err := db.Named(ctx, q, k.source.Values, name, except)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if _, changed := u.names[id]; changed {
		id = 0
	}
	return id, err
}

// add takes c as undone. A removed value whose name another has by then comes
// back as that one: see revive.
func (u undoing) add(ctx context.Context, q reader, k kindInfo, c entry) error {
	if c.Action != ActionRename && !k.account() {
		var into int64
		if c.Action == ActionMerge {
			into = u.value(c.newID)
		}
		has, err := u.named(ctx, q, k, c.OldName, into)
		if err != nil || has != 0 {
			u.now[c.oldID] = has
			return err
		}
	}
	u.names[u.value(c.oldID)] = c.OldName
	return nil
}

func (s *Service) undoable(ctx context.Context, q reader, batches []string, together bool, back []string) (map[string]string, error) {
	out := make(map[string]string, len(batches))
	for _, b := range batches {
		out[b] = whyNever
	}
	list, err := json.Marshal(batches)
	if err != nil {
		return nil, err
	}
	entries, err := readChanges(ctx, q, `WHERE c.batch IN (SELECT value FROM json_each(?)) ORDER BY c.id DESC`, string(list))
	if err != nil || len(entries) == 0 {
		return out, err
	}
	set, err := attributes.Load(ctx, q)
	if err != nil {
		return nil, err
	}
	later := map[string][]entry{}
	gone := map[int64]bool{}
	done := map[string]undoing{}
	for _, c := range entries {
		a, ok := set.ByKey(c.Kind)
		if c.Action == ActionUndo || c.Action == ActionSplit || c.Undone || !ok || a.Source() == (attributes.Source{}) ||
			a.DeletedAt != 0 && !slices.Contains(back, c.Kind) {
			continue
		}
		if _, ok := later[c.Kind]; !ok {
			if later[c.Kind], err = laterChanges(ctx, q, c.Kind, entries[len(entries)-1].id); err != nil {
				return nil, err
			}
		}
		if _, ok := done[c.Kind]; !ok {
			done[c.Kind] = undoing{map[int64]string{}, map[int64]int64{}}
		}
		why, err := s.why(ctx, q, info(a), c, later[c.Kind], gone, done[c.Kind])
		if err != nil {
			return nil, err
		}
		out[c.Batch] = why
		if together && why == "" {
			gone[c.id] = true
			if err := done[c.Kind].add(ctx, q, info(a), c); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// why asks of a standing change what its undo would, without writing.
func (s *Service) why(ctx context.Context, q reader, k kindInfo, c entry, later []entry, gone map[int64]bool, done undoing) (string, error) {
	// The administrator, so that nothing is left out of a refusal nobody reads.
	all := authz.Principal{Perms: authz.View, AllCollections: true}
	var refused *LaterChangeError
	err := blocked(all, k, c, later, gone, func(e entry) (Change, error) { return e.Change, nil })
	switch {
	case errors.As(err, &refused):
		return whyLater, nil
	case err != nil:
		return "", err
	case c.Action == ActionDelete:
		return "", nil
	}
	// Whether one of those to be undone first changes what c left behind.
	id := done.value(c.newID)
	if _, renamed := done.names[id]; !renamed && id == c.newID {
		if id, err = target(ctx, q, k, c); errors.Is(err, store.ErrNotFound) {
			return whyNever, nil
		} else if err != nil {
			return "", err
		}
	}
	if c.Action != ActionRename || k.account() {
		return "", nil
	}
	other, err := done.named(ctx, q, k, c.OldName, id)
	if err != nil || other == 0 {
		return "", err
	}
	return whyNever, nil
}

// readChanges are the recorded changes that match the rest of the query.
func readChanges(ctx context.Context, q reader, rest string, args ...any) ([]entry, error) {
	rows, err := q.QueryContext(ctx, selectChange+rest, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []entry
	for rows.Next() {
		e, err := scanChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// laterChanges are the changes to the list after the one with the id that have
// something left to undo, oldest first.
func laterChanges(ctx context.Context, q reader, kind string, after int64) ([]entry, error) {
	return readChanges(ctx, q, `WHERE c.kind = ? AND c.id > ? AND c.action <> 'undo'
		AND (c.undone_at IS NULL OR EXISTS (SELECT 1 FROM history h WHERE h.batch = c.batch AND h.undone_at IS NULL))
		ORDER BY c.id`, kind, after)
}

// blocked refuses c while a later change that still stands has renamed, merged
// or deleted what c left behind, merged another value into what c renamed, or
// given the name c would bring back to another value. It names the newest of
// that chain. later holds at least the standing changes since c, oldest first;
// those in gone are taken as undone already.
func blocked(p authz.Principal, k kindInfo, c entry, later []entry, gone map[int64]bool, tell func(entry) (Change, error)) error {
	// after is the change to look past, for changes to the value id. The value
	// is followed by id: another made under a freed name is none of c's concern.
	type chain struct {
		later   *entry
		after   int64
		value   int64
		renamed bool // value is still the one that was renamed
	}
	since := func(id int64) []entry {
		i, found := slices.BinarySearchFunc(later, id, func(e entry, id int64) int { return cmp.Compare(e.id, id) })
		if found {
			i++
		}
		return later[i:]
	}
	// An account's own name is no one else's, and a merge into it leaves it be.
	chains := []chain{{after: c.id, value: c.newID, renamed: c.Action == ActionRename && !k.account()}}
	// A part undone change has already made the old value again.
	if c.undoneAt.Valid {
		chains = append(chains, chain{after: c.id, value: c.oldID})
	}
	if !k.account() {
		if taker := nameTaker(since(c.id), c, gone); taker != nil {
			chains = append(chains, chain{taker, taker.id, taker.newID, true})
		}
	}
	// Nor does a rename of an account stand in the way of undoing its removal.
	skipRenames := k.account() && c.Action != ActionRename
	for _, at := range chains {
		for _, next := range since(at.after) {
			if at.value == 0 {
				break
			}
			into := at.renamed && next.Action == ActionMerge && next.newID == at.value
			if gone[next.id] || skipRenames && next.Action == ActionRename || next.oldID != at.value && !into {
				continue
			}
			at.later = &next
			if next.oldID == at.value {
				at.value, at.renamed = next.newID, at.renamed && next.Action == ActionRename
			}
		}
		if at.later == nil {
			continue
		}
		if !seesEverything(p) && at.later.UserID != p.UserID {
			return &LaterChangeError{}
		}
		later, err := tell(*at.later)
		if err != nil {
			return err
		}
		return &LaterChangeError{later}
	}
	return nil
}

type reader interface {
	db.Queryer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// nameTaker returns the first of the later changes that gave the name c would
// bring back to another value, or nil: a rename, and for a delete or merge also a
// merge into a value made under that name. Names are matched as db.Named does,
// so a merge into c's own target, spelt as the old name may be, takes nothing.
func nameTaker(later []entry, c entry, gone map[int64]bool) *entry {
	reads := func(name string) bool { return sameName(name, c.OldName) }
	for _, e := range later {
		if gone[e.id] || e.Action != ActionRename && (c.Action == ActionRename || e.Action != ActionMerge) {
			continue
		}
		intoTarget := e.Action == ActionMerge && e.newID == c.newID && e.NewName == c.NewName
		if reads(e.NewName) && !reads(e.OldName) && !intoTarget {
			return &e
		}
	}
	return nil
}

// leftBehind returns the id of the value c renamed or merged into, or 0. A
// value an undo reused may be spelt differently since. An account is followed
// by its id alone: what c calls it is what somebody saw.
func leftBehind(ctx context.Context, tx reader, k kindInfo, c entry) (int64, error) {
	if k.account() {
		_, err := valueName(ctx, tx, k, c.newID)
		if errors.Is(err, store.ErrNotFound) {
			return 0, nil
		}
		return c.newID, err
	}
	id, err := spelt(ctx, tx, k, c.NewName)
	if err != nil || id != 0 {
		return id, err
	}
	name, err := valueName(ctx, tx, k, c.newID)
	if errors.Is(err, store.ErrNotFound) || err == nil && !sameName(name, c.NewName) {
		return 0, nil
	}
	return c.newID, err
}

func sameName(a, b string) bool { return db.SameName(db.Straight(a), db.Straight(b)) }

// spelt returns the id of the value spelt exactly so, or 0.
func spelt(ctx context.Context, tx reader, k kindInfo, name string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM "+k.source.Values+" WHERE name = ? COLLATE BINARY", name).Scan(&id) //nolint:gosec // table names come from a fixed map
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// target is leftBehind for an undo, which cannot do without the value.
func target(ctx context.Context, tx reader, k kindInfo, c entry) (int64, error) {
	id, err := leftBehind(ctx, tx, k, c)
	if err == nil && id == 0 {
		err = store.ErrNotFound
	}
	return id, err
}

// holder is the value, other than the renamed one, that has the name the rename
// c took away, or 0.
func holder(ctx context.Context, tx reader, k kindInfo, c entry, renamed int64) (int64, error) {
	id, err := db.Named(ctx, tx, k.source.Values, c.OldName, renamed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *Service) undoRename(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, c entry, ex extra, undoBatch string) ([]int64, error) {
	id, err := target(ctx, tx, k, c)
	if err != nil {
		return nil, err
	}
	if err := checkReach(ctx, tx, p, k, id); err != nil {
		return nil, err
	}
	if k.account() {
		if _, err := tx.ExecContext(ctx, `UPDATE attribute_values SET own_name = ? WHERE id = ?`, ex.Own, id); err != nil {
			return nil, err
		}
		return s.reindexed(ctx, tx, k, id)
	}
	other, err := holder(ctx, tx, k, c, id)
	switch {
	case err != nil:
		return nil, err
	case other != 0:
		if err := checkReach(ctx, tx, p, k, other); errors.Is(err, store.ErrNotFound) {
			return nil, ErrNameUnusable
		} else if err != nil {
			return nil, err
		}
		return nil, &NameTakenError{c.OldName}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE "+k.table+" SET name = ? WHERE id = ?", c.OldName, id); err != nil { //nolint:gosec // table names come from a fixed map
		return nil, err
	}
	if err := dropBatch(ctx, tx, k, c.Batch); err != nil {
		return nil, err
	}
	if err := restoreAliases(ctx, tx, k, ex.Dropped, c.oldID, id); err != nil {
		return nil, err
	}
	field := k.field()
	if err := store.Unrenamed(ctx, tx, field, c.Batch); err != nil {
		return nil, err
	}
	// Entries made since the rename name the value as it was then.
	if err := store.Renamed(ctx, tx, field, undoBatch, id, c.NewName, id, c.OldName); err != nil {
		return nil, err
	}
	return s.reindexed(ctx, tx, k, id)
}

// reindexed refreshes the documents of the value and returns them.
func (s *Service) reindexed(ctx context.Context, tx *sql.Tx, k kindInfo, id int64) ([]int64, error) {
	docs, err := affected(ctx, tx, k, id)
	if err != nil {
		return nil, err
	}
	return docs, s.reindex(ctx, tx, docs)
}

// dropBatch takes back the other names a change added.
func dropBatch(ctx context.Context, tx *sql.Tx, k kindInfo, batch string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM attribute_aliases WHERE attribute_id = ? AND batch = ?`, k.ID, batch)
	return err
}

// undoRemoval takes back a merge or a delete on the documents p reaches, and
// reports whether it changed anything.
func (s *Service) undoRemoval(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, c entry, ex extra, out *Undone, t *touched) (bool, error) {
	var into int64
	var err error
	if c.Action == ActionMerge {
		if into, err = target(ctx, tx, k, c); err != nil {
			return false, err
		}
	}
	reached, skipped, err := s.sortDocuments(ctx, tx, p, k, c, into, out, t)
	if err != nil {
		return false, err
	}
	if !c.undoneAt.Valid {
		var left int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM history WHERE batch = ?`, c.Batch).Scan(&left); err != nil {
			return false, err
		}
		out.Skipped += c.Documents - left // purged since
	}
	if len(reached)+len(skipped) == 0 {
		if c.undoneAt.Valid {
			return false, nil
		}
		if !seesEverything(p) {
			return false, store.ErrNotFound
		}
	}
	var id int64
	if k.account() {
		id, err = reviveAccount(ctx, tx, k, c, ex, into)
	} else {
		id, err = revive(ctx, tx, k, c, into)
	}
	if err != nil {
		return false, err
	}
	field := k.field()
	if id != c.oldID {
		// History names an account by the ID each document has.
		names := []string{c.OldName}
		if k.account() {
			// Empty for a document with no printed ID.
			names = []string{""}
			for _, x := range ex.IDs {
				names = append(names, x.Shown)
			}
		}
		// While the change's own entries still carry its batch.
		for _, name := range names {
			if err := store.Revived(ctx, tx, field, c.Batch, c.oldID, name, id); err != nil {
				return false, err
			}
		}
	}
	list, err := json.Marshal(reached)
	if err != nil {
		return false, err
	}
	ids := string(list)
	now := s.now().Unix()
	type step struct {
		query string
		args  []any
	}
	var steps []step
	switch {
	case k.col != "":
		steps = append(steps, step{"UPDATE documents SET " + k.col + " = ? WHERE id IN (SELECT value FROM json_each(?))", []any{id, ids}})
	case !k.several() && into != 0:
		steps = append(steps, step{`UPDATE document_values SET value_id = ? WHERE attribute_id = ? AND value_id = ?
			AND document_id IN (SELECT value FROM json_each(?))`, []any{id, k.ID, into, ids}})
	case !k.several():
		// An account is given back with the ID the document had.
		steps = append(steps, step{`INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
			SELECT document_id, ?, ?, 1, IIF(?, COALESCE(old ->> 'printed', old ->> 'name'), '') FROM history
			WHERE batch = ? AND document_id IN (SELECT value FROM json_each(?))`, []any{k.ID, id, k.account(), c.Batch, ids}})
	default:
		if into != 0 {
			// The documents this merge itself gave the target, and the later standing merges into it on each.
			const gave = ` FROM history h WHERE h.batch = ? AND h.document_id IN (SELECT value FROM json_each(?))
				AND NOT EXISTS (SELECT 1 FROM json_each(h.old) j WHERE j.value ->> 'name' = ? COLLATE NOCASE AND j.value ->> 'by_list' IS NULL)`
			const later = ` FROM history l JOIN value_changes v ON v.batch = l.batch
				WHERE v.kind = ? AND v.action = 'merge' AND v.new_id = ? AND v.id > ? AND l.undone_at IS NULL`
			// The next such merge saw a tag this one put there, so its record must no longer say the document had it.
			steps = append(steps, step{`UPDATE history SET old = (SELECT json_group_array(json(j.value)) FROM json_each(history.old) j
				WHERE NOT (j.value ->> 'name' = ? COLLATE NOCASE AND j.value ->> 'by_list' IS NULL))
				WHERE id IN (SELECT MIN(l.id)` + later + ` AND l.document_id IN (SELECT h.document_id` + gave + `) GROUP BY l.document_id)`,
				[]any{c.NewName, c.Kind, into, c.id, c.Batch, ids, c.NewName}})
			// The target goes with the merge, so nothing later is to keep it.
			steps = append(steps, step{`UPDATE history SET new = (SELECT json_group_array(json(IIF(j.value ->> 'name' = ? COLLATE ` + db.SameNames + `,
				json_remove(j.value, '$.kept'), j.value))) FROM json_each(history.new) j)
				WHERE undone_at IS NULL AND instr(new, '"kept":true') > 0 AND id IN (SELECT n.id FROM history n
				JOIN (SELECT h.id, h.document_id, h.field` + gave + ` AND NOT EXISTS (SELECT 1` + later + ` AND l.document_id = h.document_id)) g
				ON n.document_id = g.document_id AND n.field = g.field AND n.id > g.id)`,
				[]any{c.NewName, c.Batch, ids, c.NewName, c.Kind, into, c.id}})
			steps = append(steps, step{"DELETE FROM " + k.join + " WHERE " + k.joinAlso + " AND " + k.joinCol + " = ? AND document_id IN (SELECT h.document_id" + gave + //nolint:gosec // names come from fixed text
				` AND NOT EXISTS (SELECT 1` + later + ` AND l.document_id = h.document_id))`,
				[]any{into, c.Batch, ids, c.NewName, c.Kind, into, c.id}})
		}
		insert := "INSERT OR IGNORE INTO " + k.join + " (document_id, " + k.joinCol + ") SELECT value, ? FROM json_each(?)"
		if k.added() {
			insert = "INSERT OR IGNORE INTO document_values (document_id, value_id, attribute_id, one) SELECT value, ?, " +
				strconv.FormatInt(k.ID, 10) + ", 0 FROM json_each(?)"
		}
		steps = append(steps, step{insert, []any{id, ids}})
	}
	others, err := json.Marshal(skipped)
	if err != nil {
		return false, err
	}
	steps = append(steps,
		step{`UPDATE documents SET updated_at = ? WHERE id IN (SELECT value FROM json_each(?))`, []any{now, ids}},
		step{`UPDATE history SET undone_at = ? WHERE batch = ? AND document_id IN (SELECT value FROM json_each(?))`, []any{now, c.Batch, ids}},
		// Left as they are for good: a later run is only for documents out of reach.
		step{`UPDATE history SET batch = NULL WHERE batch = ? AND undone_at IS NULL AND document_id IN (SELECT value FROM json_each(?))`, []any{c.Batch, string(others)}})
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st.query, st.args...); err != nil {
			return false, err
		}
	}
	if k.several() {
		if err := store.Kept(ctx, tx, c.Batch, reached, c.OldName); err != nil {
			return false, err
		}
	}
	if err := store.Unrenamed(ctx, tx, field, c.Batch); err != nil {
		return false, err
	}
	if id != c.oldID {
		if err := moveChanges(ctx, tx, k, c, id); err != nil {
			return false, err
		}
	}
	// Only once: what a person has done to the names and IDs since a part undo
	// is theirs.
	var followed []int64
	if !c.undoneAt.Valid {
		if err := restoreNames(ctx, tx, k, c, ex, id, into); err != nil {
			return false, err
		}
		if k.account() && into != 0 {
			if followed, err = followIDs(ctx, tx, k, c.Batch, id, into, now); err != nil {
				return false, err
			}
		}
	}
	if k.account() && into != 0 {
		if err := dropEmptied(ctx, tx, k, c, into); err != nil {
			return false, err
		}
	}
	out.Restored = len(reached)
	return true, s.reindex(ctx, tx, append(reached, followed...))
}

// dropEmptied deletes the account c merged into where taking the merge back
// leaves it no ID, document or name, and no other undo still needs it.
func dropEmptied(ctx context.Context, tx *sql.Tx, k kindInfo, c entry, into int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM attribute_values WHERE id = ?1 AND attribute_id = ?2 AND own_name = ''
		AND NOT EXISTS (SELECT 1 FROM attribute_ids WHERE attribute_id = ?2 AND value_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM attribute_aliases WHERE attribute_id = ?2 AND value_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM document_values WHERE attribute_id = ?2 AND value_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM history WHERE batch = ?3 AND undone_at IS NULL)
		AND NOT EXISTS (SELECT 1 FROM value_changes WHERE kind = ?4 AND action = 'merge' AND new_id = ?1 AND id <> ?5 AND undone_at IS NULL)`,
		into, k.ID, c.Batch, c.Kind, c.id)
	return err
}

// followIDs moves to the revived account the documents on the merge's target
// that print an ID it has again, filed there since, and returns them. Those
// still to be undone are left for their own record.
func followIDs(ctx context.Context, tx *sql.Tx, k kindInfo, batch string, id, into, now int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT document_id, printed FROM document_values WHERE attribute_id = ? AND value_id = ? AND printed <> ''
		AND document_id NOT IN (SELECT document_id FROM history WHERE batch = ? AND undone_at IS NULL)`, k.ID, into, batch)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	printed := map[int64]string{}
	for rows.Next() {
		var doc int64
		var as string
		if err := rows.Scan(&doc, &as); err != nil {
			return nil, err
		}
		printed[doc] = as
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var moved []int64
	for doc, as := range printed {
		owner, err := idOwner(ctx, tx, k, as)
		if err != nil {
			return nil, err
		}
		if owner != id {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE document_values SET value_id = ? WHERE attribute_id = ? AND document_id = ?`, id, k.ID, doc); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET updated_at = ? WHERE id = ?`, now, doc); err != nil {
			return nil, err
		}
		moved = append(moved, doc)
	}
	slices.Sort(moved)
	return moved, nil
}

// restoreNames gives the revived value its other names and IDs again. What has
// left the merge's target since, or is another's by now, stays where it is.
func restoreNames(ctx context.Context, tx *sql.Tx, k kindInfo, c entry, ex extra, id, into int64) error {
	if err := dropBatch(ctx, tx, k, c.Batch); err != nil {
		return err
	}
	if into == 0 {
		if err := restoreAliases(ctx, tx, k, ex.Aliases, c.oldID, id); err != nil {
			return err
		}
	} else {
		for _, a := range ex.Aliases {
			if _, err := tx.ExecContext(ctx, `UPDATE attribute_aliases SET value_id = ? WHERE attribute_id = ? AND name = ? AND value_id = ? AND batch = ?`,
				id, k.ID, a.Name, into, a.Batch); err != nil {
				return err
			}
		}
	}
	if err := restoreAliases(ctx, tx, k, ex.Dropped, c.oldID, id); err != nil {
		return err
	}
	if !k.account() {
		return nil
	}
	for _, x := range ex.IDs {
		var err error
		if into == 0 {
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`, k.ID, x.Norm, id, x.Shown)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE attribute_ids SET value_id = ? WHERE attribute_id = ? AND norm = ? AND value_id = ?`, id, k.ID, x.Norm, into)
		}
		if err != nil {
			return err
		}
	}
	if into != 0 {
		if err := keepNamed(ctx, tx, k, into); err != nil {
			return err
		}
	}
	return keepNamed(ctx, tx, k, id)
}

// sortDocuments splits the documents still to undo into those to put back and
// those that no longer hold what the change gave them, counting in out those p
// does not reach.
func (s *Service) sortDocuments(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, c entry, into int64, out *Undone, t *touched) (put, skipped []int64, err error) {
	hidden, hargs := hiddenScope(p, "d")
	holds, args := "1", []any{}
	link := "EXISTS (SELECT 1 FROM " + k.join + " j WHERE j.document_id = d.id AND " + k.joinAlso
	switch {
	case k.col == "" && c.Action == ActionMerge:
		holds, args = link+" AND j."+k.joinCol+" = ?", []any{into}
		// Still with the ID it came with, not one read on it since.
		if k.account() {
			holds += " AND j.printed = COALESCE(h.old ->> 'printed', h.old ->> 'name')"
		}
		holds += ")"
	case k.col != "" && c.Action == ActionDelete:
		holds = "d." + k.col + " IS NULL"
	case k.col != "":
		holds, args = "d."+k.col+" IS ?", []any{into}
	case !k.several():
		holds = "NOT " + link + ")"
	}
	args = append(append(hargs, args...), c.Batch)
	rows, err := tx.QueryContext(ctx, "SELECT d.id, d.trashed_at IS NOT NULL, "+hidden+", "+holds+ //nolint:gosec // columns and scopes come from fixed text
		" FROM history h JOIN documents d ON d.id = h.document_id WHERE h.batch = ? AND h.undone_at IS NULL", args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	put, skipped = []int64{}, []int64{}
	for rows.Next() {
		var id int64
		var trashed, unseen, held bool
		if err := rows.Scan(&id, &trashed, &unseen, &held); err != nil {
			return nil, nil, err
		}
		switch {
		case unseen:
			out.OutOfReach++
			if trashed {
				t.trashedOutOfReach++
			}
		case held:
			put = append(put, id)
		default:
			skipped = append(skipped, id)
			out.Skipped++
		}
	}
	t.restored, t.skipped = put, skipped
	return put, skipped, rows.Err()
}

// moveChanges points the recorded changes of the value c removed at its new id.
// Ids were once reused, so it walks back from c through the names the value had.
func moveChanges(ctx context.Context, tx *sql.Tx, k kindInfo, c entry, id int64) error {
	// An account's changes are newer than that, and name it only as somebody saw it.
	if k.account() {
		for _, column := range []string{"old_id", "new_id"} {
			if _, err := tx.ExecContext(ctx, "UPDATE value_changes SET "+column+" = ? WHERE kind = ? AND id <= ? AND "+column+" = ?", //nolint:gosec // two column names
				id, c.Kind, c.id, c.oldID); err != nil {
				return err
			}
		}
		return nil
	}
	rows, err := tx.QueryContext(ctx, selectChange+`WHERE c.kind = ? AND c.id <= ? AND c.action <> 'undo' ORDER BY c.id DESC`, c.Kind, c.id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	type move struct{ row, oldID, newID int64 }
	var moves []move
	for name := c.OldName; rows.Next(); {
		e, err := scanChange(rows)
		if err != nil {
			return err
		}
		m := move{e.id, e.oldID, e.newID}
		if e.newID == c.oldID && sameName(e.NewName, name) {
			m.newID = id
			if e.Action == ActionRename {
				m.oldID, name = id, e.OldName
			}
		} else if e.oldID == c.oldID && e.Action != ActionRename && sameName(e.OldName, name) {
			m.oldID = id
		}
		if m.oldID != e.oldID || m.newID != e.newID {
			moves = append(moves, m)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, m := range moves {
		if _, err := tx.ExecContext(ctx, `UPDATE value_changes SET old_id = ?, new_id = NULLIF(?, 0) WHERE id = ?`, m.oldID, m.newID, m.row); err != nil {
			return err
		}
	}
	return nil
}

// revive makes the removed value again by name, or takes the one of exactly that
// name made since, never into, the merge's own target: a look-alike may be a
// value of its own. It keeps the old id when that is free.
func revive(ctx context.Context, tx *sql.Tx, k kindInfo, c entry, into int64) (int64, error) {
	id, err := db.Named(ctx, tx, k.source.Values, c.OldName, 0)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err == nil && id != into {
		name, err := valueName(ctx, tx, k, id)
		if err != nil || db.SameName(name, c.OldName) {
			return id, err
		}
	}
	columns, values, args := "name", "?", []any{c.oldID, c.oldID, c.OldName}
	if k.added() {
		columns, values, args = "attribute_id, name", "?, ?", []any{c.oldID, c.oldID, k.ID, c.OldName}
	}
	r, err := tx.ExecContext(ctx, "INSERT INTO "+k.table+" (id, "+columns+") VALUES ((SELECT ? WHERE NOT EXISTS (SELECT 1 FROM "+k.table+" WHERE id = ?)), "+values+")", args...) //nolint:gosec // table names come from a fixed map
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// reviveAccount is revive for an account: it takes the one made since that has
// the ID the removed one was named by, never into.
func reviveAccount(ctx context.Context, tx *sql.Tx, k kindInfo, c entry, ex extra, into int64) (int64, error) {
	owner, err := idOwner(ctx, tx, k, ex.Name)
	if err != nil {
		return 0, err
	}
	if owner != 0 && owner != into {
		// A name cleared since a part undo stays cleared.
		if !c.undoneAt.Valid {
			_, err = tx.ExecContext(ctx, `UPDATE attribute_values SET own_name = ? WHERE id = ? AND own_name = ''`, ex.Own, owner)
		}
		return owner, err
	}
	// The target may have come to be named by that ID, which is leaving it.
	if err := freeName(ctx, tx, k, ex.Name, ex.IDs); err != nil {
		return 0, err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO attribute_values (id, attribute_id, name, own_name)
		VALUES ((SELECT ? WHERE NOT EXISTS (SELECT 1 FROM attribute_values WHERE id = ?)), ?, ?, ?)`, c.oldID, c.oldID, k.ID, ex.Name, ex.Own)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func jsonOf(v []idShown) string {
	b, _ := json.Marshal(v)
	return string(b)
}
