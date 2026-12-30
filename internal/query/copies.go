package query

import (
	"strings"

	"github.com/rossetv/archive/internal/authz"
)

// The statuses a filter and a facet go by.
const (
	statusReady      = "ready"
	statusProcessing = "processing"
	statusNeeds      = "needs_look"
)

// Held is the condition for a paper (table alias alias) that waits unfiled for a
// person to say which scan of it to keep. Nothing else tells that it does: its
// status and step are only what the screen shows.
func Held(alias string) string { return alias + ".held = 1" }

// MayAnswer is the condition for a pair (table alias pair of copy_pairs) that p
// may answer: p may view, edit and trash, sees both papers, in Trash or not, and
// is not Claude.
func MayAnswer(p authz.Principal, pair string) (string, []any) {
	if p.ViaClaude || !p.Has(authz.View|authz.Edit|authz.Trash) {
		return "0", nil
	}
	old, oldArgs := authz.Visible(p, "co", authz.Live)
	oldTrash, oldTrashArgs := authz.Visible(p, "co", authz.InTrash)
	neu, newArgs := authz.Visible(p, "cn", authz.Live)
	newTrash, newTrashArgs := authz.Visible(p, "cn", authz.InTrash)
	args := append(append(append(oldArgs, oldTrashArgs...), newArgs...), newTrashArgs...)
	return "EXISTS (SELECT 1 FROM documents co, documents cn WHERE co.id = " + pair + ".old_id AND cn.id = " + pair + ".new_id AND (" +
		old + " OR " + oldTrash + ") AND (" + neu + " OR " + newTrash + "))", args
}

// askedIDs selects the papers p is to see as needing a look for an open question
// of which of two scans to keep: those that ask one p may answer. Claude answers
// none, but is told that a paper it sees both scans of waits.
func askedIDs(p authz.Principal) (string, []any) {
	cond, args := MayAnswer(p, "cp")
	if p.ViaClaude {
		old, oldArgs := authz.Visible(p, "co", authz.Live)
		neu, newArgs := authz.Visible(p, "cn", authz.Live)
		cond = "EXISTS (SELECT 1 FROM documents co, documents cn WHERE co.id = cp.old_id AND cn.id = cp.new_id AND " + old + " AND " + neu +
			") AND cp.asks_id IN (SELECT id FROM documents WHERE held = 1)"
		args = append(oldArgs, newArgs...)
	}
	// The state list is what lets SQLite use the index on the live pairs.
	return "SELECT cp.asks_id FROM copy_pairs cp WHERE cp.state IN ('finding', 'open') AND cp.state = 'open' AND " + cond, args
}

// statusSQL is the condition for papers that p sees with one of statuses. The
// lists of what is being read and what needs a look are short and asked for
// often, so they are found by id rather than by walking the library.
func statusSQL(p authz.Principal, alias string, statuses []string) (string, []any) {
	var either []string
	var args []any
	for _, s := range statuses {
		asked, askedArgs := askedIDs(p)
		byStatus := "SELECT id FROM documents WHERE status = ? AND held = 0"
		switch s {
		case statusNeeds:
			either = append(either, alias+".id IN ("+byStatus+" UNION ALL "+asked+")")
		case statusProcessing:
			either = append(either, alias+".id IN ("+byStatus+" UNION ALL SELECT id FROM documents WHERE held = 1) AND "+alias+".id NOT IN ("+asked+")")
		default:
			either = append(either, alias+".status = ? AND NOT "+Held(alias)+" AND "+alias+".id NOT IN ("+asked+")")
		}
		args = append(append(args, s), askedArgs...)
	}
	return "((" + strings.Join(either, ") OR (") + "))", args
}

// statusSeen is the status of a paper (table alias alias) as p sees it, the one
// value statusSQL matches it under.
func statusSeen(p authz.Principal, alias string) (string, []any) {
	asked, args := askedIDs(p)
	return "CASE WHEN " + alias + ".id IN (" + asked + ") THEN '" + statusNeeds + "' WHEN " + Held(alias) + " THEN '" + statusProcessing + "' ELSE " + alias + ".status END", args
}
