package web

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

// How many entries lately has where none are asked for, and at most: far more
// than there is to go back to, and safe to count past.
const (
	latelyCount = 30
	latelyMost  = 1 << 20
)

// How many of the newest papers the answer holds.
const cameCount = 10

func (d *Docs) activity(r *Registry) {
	r.Handle("GET", "/api/activity", authz.View, d.activityGet)
	r.Handle("GET", "/api/changes/{id}/{first}", authz.View, d.changeGet)
	r.Handle("GET", "/api/changes/{id}/papers", authz.View, d.changePapers)
	r.Handle("POST", "/api/changes/{batch}/undo", authz.View, d.changeUndo)
	r.Handle("POST", "/api/changes/{id}/{first}/undo", authz.View, d.undoLine)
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
	latest, err := d.newest(ctx, p, r.URL.Query().Get("show"), count, from)
	if err != nil {
		docsFail(w, err)
		return
	}
	out.Lately, out.Came, out.Changed = latest.lately, latest.came, latest.changed
	// Only whoever may see all of it is told that there is nothing: anybody else would learn that there is.
	if p.Admin() && seesEverything(p) {
		if out.New, err = d.holdsNothing(ctx); err != nil {
			docsFail(w, err)
			return
		}
	}
	JSON(w, http.StatusOK, out)
}

// holdsNothing reports whether the archive has no document, change or held mail.
func (d *Docs) holdsNothing(ctx context.Context) (bool, error) {
	var nothing bool
	err := d.DB.R.QueryRowContext(ctx, `SELECT NOT (EXISTS (SELECT 1 FROM documents) OR EXISTS (SELECT 1 FROM held_mail)
		OR EXISTS (SELECT 1 FROM value_changes) OR EXISTS (SELECT 1 FROM attribute_changes) OR EXISTS (SELECT 1 FROM reprocess_runs))`).Scan(&nothing)
	return nothing, err
}

// newest is what the answer takes from the newest documents and changes.
type newest struct {
	lately  api.Lately
	came    []api.DocumentRow
	changed []api.ChangeLine
}

// newest is the newest documents and lines of changes p may see, merged as
// lately, count of them or, where from is set, all of them since that second if
// those are more. show keeps one kind of lately where it is "documents" or
// "changes"; came and changed, the newest documents and the desk's lines, are
// whatever it and count and from say.
func (d *Docs) newest(ctx context.Context, p authz.Principal, show string, count int, from int64) (newest, error) {
	if count <= 0 {
		count = latelyCount
	}
	count = min(count, latelyMost)
	out := api.Lately{Entries: []api.LatelyEntry{}}
	all := newest{lately: out, came: []api.DocumentRow{}, changed: []api.ChangeLine{}}
	set, err := attributes.Load(ctx, d.DB.R)
	if err != nil {
		return all, err
	}
	where, args := claudeScope(p, set)
	out.Changes = where != "" || p.Admin()
	var merged latelyMerged
	var documents []api.DocumentRow
	reading := &changeReading{d: d, p: p, where: where, args: args}
	// One past the count, of each kind, tells whether there is an older one. A
	// line or from may reach past what was read: more is read until neither does.
	for limit := count + 1; ; limit *= 2 {
		if show != "changes" {
			if documents, err = d.newestDocuments(ctx, p, limit); err != nil {
				return all, err
			}
		}
		var lines []*changeLine
		exhausted := true
		if show != "documents" {
			if lines, exhausted, err = reading.lines(ctx, limit); err != nil {
				return all, err
			}
		}
		if merged, err = mergeLately(documents, lines, count, from); err != nil {
			return all, err
		}
		open := slices.ContainsFunc(merged.shown, func(l *changeLine) bool { return !l.closed })
		if (exhausted || len(merged.shown) < len(lines) && !open) &&
			(len(documents) < limit || len(merged.entries)-len(merged.shown) < limit) {
			break
		}
	}
	out.Entries, out.More = merged.entries, merged.more
	desk, err := d.deskChanges(ctx, reading, time.Now().Unix())
	if err != nil {
		return all, err
	}

	// Fewer documents than were asked for are all there are.
	if show == "changes" || len(documents) < cameCount {
		if documents, err = d.newestDocuments(ctx, p, cameCount); err != nil {
			return all, err
		}
	}
	all.came = append(all.came, documents[:min(len(documents), cameCount)]...)

	f, err := d.lineFacts(ctx, p, set, where, args, slices.Concat(merged.shown, desk))
	if err != nil {
		return all, err
	}
	for i, l := range merged.shown {
		line, err := d.wholeLine(ctx, f, l)
		if err != nil {
			return all, err
		}
		out.Entries[merged.at[i]] = api.LatelyEntry{At: line.At, Line: &line}
	}
	for _, l := range desk {
		line, err := d.wholeLine(ctx, f, l)
		if err != nil {
			return all, err
		}
		all.changed = append(all.changed, line)
	}
	all.lately = out
	return all, nil
}

// changeReading is the newest changes of one request, read once however many of
// its lines are looked at.
type changeReading struct {
	d     *Docs
	p     authz.Principal
	where string
	args  []any
	read  []claudeEntry
	asked int
	// Whether several use Claude takes a pass over all they changed.
	several sql.NullBool
}

// lines are the lines of the newest limit changes, and whether there are no older
// changes than those.
func (c *changeReading) lines(ctx context.Context, limit int) ([]*changeLine, bool, error) {
	if limit > c.asked {
		read, err := c.d.newestChanges(ctx, c.p, c.where, c.args, limit, &c.several)
		if err != nil {
			return nil, false, err
		}
		c.read, c.asked = read, limit
	}
	exhausted := len(c.read) < limit
	return groupLines(c.read[:min(len(c.read), limit)], c.p.UserID, exhausted), exhausted, nil
}

// deskChanges are the desk's lines, read until none of them, nor any that could
// take the place of one, can still grow.
func (d *Docs) deskChanges(ctx context.Context, reading *changeReading, now int64) ([]*changeLine, error) {
	p, own := reading.p, false
	if p.Admin() {
		if err := d.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM value_changes WHERE user_id = ?1 AND at >= ?2 AND via_claude = 0 AND action = 'rename')
			OR EXISTS (SELECT 1 FROM attribute_changes WHERE user_id = ?1 AND at >= ?2 AND via_claude = 0 AND action IN ('add', 'edit', 'put_back'))`,
			p.UserID, now-deskOwn).Scan(&own); err != nil {
			return nil, err
		}
	}
	for limit := max(4*deskLines, reading.asked); ; limit *= 4 {
		lines, exhausted, err := reading.lines(ctx, limit)
		if err != nil {
			return nil, err
		}
		picked := pickDesk(lines, now, p.UserID)
		if exhausted {
			return picked, nil
		}
		read := lines[len(lines)-1].oldest().at
		ownFound := slices.ContainsFunc(picked, func(l *changeLine) bool { return l.quiet })
		open := slices.ContainsFunc(lines, func(l *changeLine) bool {
			return !l.closed && (l.newest().at >= now-deskRecent || slices.Contains(picked, l))
		})
		if len(picked) == deskLines && !open && read < now-deskRecent && (!own || ownFound || read < now-deskOwn) {
			return picked, nil
		}
	}
}

// latelyMerged is documents and lines of changes as one list, newest first. A
// line's entry is empty: shown holds the lines and at where each stands.
type latelyMerged struct {
	entries []api.LatelyEntry
	shown   []*changeLine
	at      []int
	more    bool
}

// mergeLately takes the count newest and any others since from. A line is placed
// by its newest change.
func mergeLately(documents []api.DocumentRow, lines []*changeLine, count int, from int64) (latelyMerged, error) {
	out := latelyMerged{entries: []api.LatelyEntry{}}
	for len(documents)+len(lines) > 0 {
		var added time.Time
		if len(documents) > 0 {
			var err error
			if added, err = time.Parse(time.RFC3339, documents[0].AddedAt); err != nil {
				return out, err
			}
		}
		isLine := len(lines) > 0 && (len(documents) == 0 || lines[0].newest().at >= added.Unix())
		next := added.Unix()
		if isLine {
			next = lines[0].newest().at
		}
		if len(out.entries) >= count && (from == 0 || next < from) {
			break
		}
		if isLine {
			out.shown, out.at = append(out.shown, lines[0]), append(out.at, len(out.entries))
			out.entries, lines = append(out.entries, api.LatelyEntry{}), lines[1:]
			continue
		}
		out.entries = append(out.entries, api.LatelyEntry{At: documents[0].AddedAt, Document: &documents[0]})
		documents = documents[1:]
	}
	out.more = len(documents)+len(lines) > 0
	return out, nil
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
func (d *Docs) newestChanges(ctx context.Context, p authz.Principal, where string, args []any, limit int, several *sql.NullBool) ([]claudeEntry, error) {
	var claude []claudeEntry
	var err error
	var runs, people []claudeEntry
	// Answers of which scan to keep go to those who see changes to papers.
	if where != "" {
		if claude, err = d.claudeNewest(ctx, where, args, limit); err != nil {
			return nil, err
		}
		if people, err = d.copyChanges(ctx, p, limit); err != nil {
			return nil, err
		}
	}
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
		people = mergeChanges(people, lists, attrs)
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
	if !several.Valid {
		many, err := d.severalUseClaude(ctx, p, where, args, ran)
		if err != nil {
			return nil, err
		}
		*several = sql.NullBool{Bool: many, Valid: true}
	}
	for i := range out {
		out[i].nameless = out[i].claude && !several.Bool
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

func (d *Docs) changeGet(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), docsPrincipal(r)
	set, err := attributes.Load(ctx, d.DB.R)
	if err != nil {
		docsFail(w, err)
		return
	}
	where, args := claudeScope(p, set)
	line, err := d.lineAt(ctx, p, where, args, r.PathValue("id"), r.PathValue("first"))
	if err == nil && line.newest().answer != nil {
		// Its line says it all.
		err = store.ErrNotFound
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	f, err := d.lineFacts(ctx, p, set, where, args, []*changeLine{line})
	if err != nil {
		docsFail(w, err)
		return
	}
	out, err := d.lineDetail(ctx, f, line)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) changePapers(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), docsPrincipal(r)
	set, err := attributes.Load(ctx, d.DB.R)
	if err != nil {
		docsFail(w, err)
		return
	}
	where, args := claudeScope(p, set)
	f, changes, err := d.thingAt(ctx, p, set, where, args, r.PathValue("id"))
	if err != nil {
		docsFail(w, err)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	out, err := d.thingPage(ctx, f, changes, after)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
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
