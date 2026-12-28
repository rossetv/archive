package web

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/seclog"
)

// How many entries lately has where none are asked for, and at most: far more
// than there is to go back to, and safe to count past.
const (
	latelyCount = 30
	latelyMost  = 1 << 20
)

// Changes one maker made this close together are one line of the page.
const latelyTogether = 10 * 60

func (d *Docs) activity(r *Registry) {
	r.Handle("GET", "/api/activity", authz.View, d.activityGet)
	r.Handle("POST", "/api/changes/{batch}/undo", authz.ManageSettings, d.changeUndo)
	r.Handle("POST", "/api/held/{id}/accept", authz.ManageSettings, d.heldAccept)
	r.Handle("POST", "/api/held/{id}/drop", authz.ManageSettings, d.heldDrop)
	r.Handle("POST", "/api/held/{id}/allow", authz.ManageSettings, d.heldAllow)
	r.Handle("POST", "/api/held/{id}/undrop", authz.ManageSettings, d.heldUndrop)
	r.Handle("GET", "/api/held/{id}/text", authz.ManageSettings, d.heldText)
	r.Handle("GET", "/api/held/{id}/files", authz.ManageSettings, d.heldFiles)
	r.Handle("GET", "/api/held/{id}/files/{n}/preview", authz.ManageSettings, d.heldPreview)
}

func (d *Docs) activityGet(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), docsPrincipal(r)
	arr, err := d.Store.Arrivals(ctx, p)
	if err != nil {
		docsFail(w, err)
		return
	}
	processing, _, err := d.Store.ArrivalCounts(ctx, p)
	if err != nil {
		docsFail(w, err)
		return
	}
	waiting, err := d.Store.Waiting(ctx, p)
	if err != nil {
		docsFail(w, err)
		return
	}
	out := api.ActivityResponse{Processing: arr.Processing, NeedsLook: arr.NeedsLook, ProcessingTotal: processing, NeedsLookTotal: waiting.Total, NeedsLookCauses: waiting.Causes, RetryIDs: waiting.Retry, Held: []api.HeldMail{}, Warnings: []api.HealthPart{}}
	if out.RulesNeed, err = rulesNeeding(ctx, d.DB, p); err != nil {
		docsFail(w, err)
		return
	}
	// Held mail is in no collection yet: it is for those who may decide on it.
	if d.Mail != nil && p.Admin() && seesEverything(p) {
		held, err := d.Mail.ListHeld(ctx)
		if err != nil {
			docsFail(w, err)
			return
		}
		for _, h := range held {
			out.Held = append(out.Held, api.HeldMail{ID: h.ID, From: h.From, Subject: h.Subject, Files: h.Files, ReceivedAt: h.ReceivedAt.UTC().Format("2006-01-02T15:04:05Z07:00"), Reason: h.Reason, CanAllow: h.CanAllow, Filed: h.Filed})
		}
	}
	if d.Warnings != nil {
		if ws := d.Warnings(ctx, p); ws != nil {
			out.Warnings = ws
		}
	}
	count, _ := strconv.Atoi(r.URL.Query().Get("count"))
	var from int64
	if t, err := time.Parse(time.RFC3339, r.URL.Query().Get("from")); err == nil {
		from = t.Unix()
	}
	if out.Lately, err = d.lately(ctx, p, r.URL.Query().Get("show"), count, from); err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// lately merges the newest documents and the newest changes p may see, count
// of them or, where from is set, all of them since that second if those are more.
// The older changes that belong to the last group of changes among those follow.
// show keeps one kind where it is "documents" or "changes".
func (d *Docs) lately(ctx context.Context, p authz.Principal, show string, count int, from int64) (api.Lately, error) {
	if count <= 0 {
		count = latelyCount
	}
	count = min(count, latelyMost)
	out := api.Lately{Entries: []api.LatelyEntry{}}
	set, err := attributes.Load(ctx, d.DB.R)
	if err != nil {
		return out, err
	}
	where, args := claudeScope(p, set)
	out.Changes = where != "" || p.Admin()
	var merged latelyMerged
	// One past the count, of each kind, tells whether there is an older one. A
	// group or from may reach past what was read: more is read until neither does.
	for limit := count + 1; ; limit *= 2 {
		var documents []api.DocumentRow
		if show != "changes" {
			if documents, err = d.newestDocuments(ctx, p, limit); err != nil {
				return out, err
			}
		}
		var changes []claudeEntry
		if show != "documents" {
			if changes, err = d.newestChanges(ctx, p, where, args, limit); err != nil {
				return out, err
			}
		}
		if merged, err = mergeLately(documents, changes, count, from); err != nil {
			return out, err
		}
		if (len(changes) < limit || len(merged.shown) < limit) &&
			(len(documents) < limit || len(merged.entries)-len(merged.shown) < limit) {
			break
		}
	}
	out.Entries, out.More = merged.entries, merged.more
	shown, at := merged.shown, merged.at
	rows, err := d.claudeRows(ctx, p, set, where, args, shown)
	if err != nil {
		return out, err
	}
	worded := map[string]claudeChange{}
	for _, row := range rows {
		worded[row.ID] = row
	}
	for i, c := range shown {
		row, ok := worded[c.row()]
		if !ok {
			continue
		}
		maker := c.user
		if c.nameless {
			row.Who, maker = "", 0
		}
		change := &api.LatelyChange{ChangeRow: changeRow(row), Trash: row.Trash, Claude: c.claude, Maker: maker}
		if a := c.attr; a != nil && a.Action == "edit" && a.New.Rule != nil && a.New == (attrchange.Patch{Rule: a.New.Rule}) {
			change.Rule = a.Key
		}
		out.Entries[at[i]] = api.LatelyEntry{At: row.At, Change: change}
	}
	// A change that went while it was being read leaves no gap.
	out.Entries = slices.DeleteFunc(out.Entries, func(e api.LatelyEntry) bool { return e.Document == nil && e.Change == nil })
	return out, nil
}

// latelyMerged is documents and changes as one list, newest first. A change's
// entry is empty: shown holds the changes and at where each stands.
type latelyMerged struct {
	entries []api.LatelyEntry
	shown   []claudeEntry
	at      []int
	more    bool
}

// mergeLately takes the count newest and any others since from, and then the
// changes that still belong to the last group of changes among them.
func mergeLately(documents []api.DocumentRow, changes []claudeEntry, count int, from int64) (latelyMerged, error) {
	out := latelyMerged{entries: []api.LatelyEntry{}}
	take := func() {
		out.shown, out.at = append(out.shown, changes[0]), append(out.at, len(out.entries))
		out.entries, changes = append(out.entries, api.LatelyEntry{}), changes[1:]
	}
	for len(documents)+len(changes) > 0 {
		var added time.Time
		if len(documents) > 0 {
			var err error
			if added, err = time.Parse(time.RFC3339, documents[0].AddedAt); err != nil {
				return out, err
			}
		}
		isChange := len(changes) > 0 && (len(documents) == 0 || changes[0].at >= added.Unix())
		next := added.Unix()
		if isChange {
			next = changes[0].at
		}
		if len(out.entries) >= count && (from == 0 || next < from) {
			break
		}
		if isChange {
			take()
			continue
		}
		out.entries = append(out.entries, api.LatelyEntry{At: documents[0].AddedAt, Document: &documents[0]})
		documents = documents[1:]
	}
	for len(changes) > 0 && len(out.shown) > 0 && together(out.shown[len(out.shown)-1], changes[0]) {
		take()
	}
	out.more = len(documents)+len(changes) > 0
	return out, nil
}

// together reports whether the page shows older on one line with newer, the
// change above it: by one maker, and close in time.
func together(newer, older claudeEntry) bool {
	// Where names are left out, one person alone uses Claude.
	sameUser := newer.nameless || newer.user == older.user && (newer.claude || newer.user != 0)
	return sameUser && newer.claude == older.claude && newer.at-older.at <= latelyTogether
}

// newestDocuments are the last limit documents added that are ready to read.
func (d *Docs) newestDocuments(ctx context.Context, p authz.Principal, limit int) ([]api.DocumentRow, error) {
	var out []api.DocumentRow
	cursor := ""
	for len(out) < limit {
		page, err := d.Store.List(ctx, p, query.Filter{Which: authz.Live, Statuses: []string{"ready"}}, query.SortAdded, cursor, limit-len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, page.Documents...)
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	return out, nil
}

// newestChanges are every change p may hear of, newest first, at least limit of
// them where there are that many. where and args are claudeScope's.
func (d *Docs) newestChanges(ctx context.Context, p authz.Principal, where string, args []any, limit int) ([]claudeEntry, error) {
	var claude []claudeEntry
	var err error
	if where != "" {
		if claude, err = d.claudeNewest(ctx, where, args, limit); err != nil {
			return nil, err
		}
	}
	var runs, people []claudeEntry
	if p.Admin() {
		lists, err := d.Taxonomy.ListedChanges(ctx, p, true, limit)
		if err != nil {
			return nil, err
		}
		attrs, err := d.Attributes.Changes(ctx, p, true, limit)
		if err != nil {
			return nil, err
		}
		claude = mergeChanges(claude, lists, attrs)
		if lists, err = d.Taxonomy.ListedChanges(ctx, p, false, limit); err != nil {
			return nil, err
		}
		if attrs, err = d.Attributes.Changes(ctx, p, false, limit); err != nil {
			return nil, err
		}
		people = mergeChanges(nil, lists, attrs)
		if runs, err = d.runChanges(ctx, p); err != nil {
			return nil, err
		}
	}
	for i := range claude {
		claude[i].claude = true
	}
	// First among those of one second: a run is started after what it is about.
	out := slices.Concat(runs, claude, people)
	// Names tell the people who use Claude apart, so they show only where there
	// is more than one.
	var ran []int64
	for _, r := range runs {
		if r.claude {
			ran = append(ran, r.user)
		}
	}
	several, err := d.severalUseClaude(ctx, p, where, args, ran)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].nameless = out[i].claude && !several
	}
	slices.SortStableFunc(out, func(a, b claudeEntry) int { return cmp.Compare(b.at, a.at) })
	return out, nil
}

// severalUseClaude reports whether more than one person made the changes by
// Claude that p may hear of: all of them, not only those listed, so that names
// do not come and go with how many are asked for. where and args are
// claudeScope's, and ran holds who started each reprocessing by Claude.
func (d *Docs) severalUseClaude(ctx context.Context, p authz.Principal, where string, args []any, ran []int64) (bool, error) {
	var from []string
	var all []any
	if where != "" {
		from = append(from, `SELECT DISTINCT COALESCE(h.user_id, 0) FROM history h INDEXED BY history_claude CROSS JOIN documents d ON d.id = h.document_id WHERE `+where)
		all = append(all, args...)
	}
	if p.Admin() {
		// A split is stored as an undo is, and is listed all the same.
		for _, listed := range []string{`value_changes WHERE (action <> 'undo' OR IFNULL(extra ->> 'split', 0))`, `attribute_changes WHERE action <> 'undo'`} {
			from = append(from, `SELECT COALESCE(user_id, 0) FROM `+listed+` AND via_claude = 1 AND (? OR user_id = ?)`)
			all = append(all, seesEverything(p), p.UserID)
		}
	}
	if len(ran) > 0 {
		from = append(from, `SELECT value FROM json_each(?)`)
		all = append(all, jsonList(ran))
	}
	if len(from) == 0 {
		return false, nil
	}
	var n int
	//nolint:gosec // fixed text, and claudeScope's condition, which binds its values
	err := d.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+strings.Join(from, " UNION ")+` LIMIT 2)`, all...).Scan(&n)
	return n > 1, err
}

// mayDecideHeld answers for a person who may not decide where held mail goes.
func mayDecideHeld(w http.ResponseWriter, r *http.Request) bool {
	p := docsPrincipal(r)
	if seesEverything(p) {
		return true
	}
	refusal := sightRefusal(p, errNeedsAllCollections)
	Error(w, refusal.status, refusal.msg)
	return false
}

func (d *Docs) heldAccept(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	var req api.AcceptHeldRequest
	if !docsDecode(w, r, &req) {
		return
	}
	if req.UserID < 1 {
		Error(w, http.StatusBadRequest, "user_id is required")
		return
	}
	n, kept, err := d.Mail.AcceptHeld(r.Context(), id, req.UserID)
	if err != nil {
		heldFail(w, err)
		return
	}
	d.audit(r, seclog.HeldAccepted, map[string]any{"held": id, "for_user": req.UserID, "kept": n == 0})
	JSON(w, http.StatusOK, api.AcceptHeldResponse{DocumentsFiled: n, Kept: kept})
}

func (d *Docs) heldDrop(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	if err := d.Mail.DropHeld(r.Context(), id, docsPrincipal(r).UserID); err != nil {
		docsFail(w, err)
		return
	}
	d.audit(r, seclog.HeldDropped, map[string]any{"held": id})
	JSON(w, http.StatusOK, api.DropHeldResponse{Undo: true})
}
