package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// namesPerKind is how many of the most used names of each kind go to the
// model; classify sends no more than this anyway.
const namesPerKind = 200

// ref is how history holds a taxonomy value.
type ref struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Set on the old value of a collection entry when the document was still waiting for the rules.
	Waiting bool `json:"waiting,omitempty"`
}

func refJSON(id sql.NullInt64, name string) any {
	if !id.Valid {
		return nil
	}
	b, _ := json.Marshal(ref{ID: id.Int64, Name: name})
	return string(b)
}

func strJSON(s string) any {
	b, _ := json.Marshal(s)
	return string(b)
}

// errRulesNotAsked marks a classification that no longer fits the document.
var errRulesNotAsked = errors.New("the collection was handed back to the rules during the call")

// classify asks the classifying model for the document's details and applies
// the ones no person has set, then files the document in its collection.
func (p *Pipeline) classify(ctx context.Context, job jobs.Job) error {
	err := p.classifyOnce(ctx, job)
	// Asked again at once, now with the rules, not after the job's wait.
	if errors.Is(err, errRulesNotAsked) {
		err = p.classifyOnce(ctx, job)
	}
	return err
}

func (p *Pipeline) classifyOnce(ctx context.Context, job jobs.Job) error {
	d, ok, err := p.load(ctx, job.DocumentID)
	if err != nil || !ok {
		return err
	}
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	c, err := p.client(ctx, cfg.Classify)
	if err != nil {
		return p.aiFailure(ctx, d.id, KindClassify, err)
	}
	if err := p.setStep(ctx, d.id, stepClassifying); err != nil {
		return err
	}
	in, set, err := p.classifyInput(ctx, d)
	if err != nil {
		return err
	}
	blank := true
	for _, pg := range in.Pages {
		blank = blank && strings.TrimSpace(pg.Text) == ""
	}
	if blank {
		return p.needsLook(ctx, d.id, "No text to classify", fixRetry)
	}
	var res classify.Result
	err = p.withLimit(ctx, d.id, cfg, cfg.Classify.Provider, c, func() (err error) {
		res, err = classify.Classify(ctx, c, cfg.Classify.Model, in)
		return err
	})
	if err != nil {
		return p.aiFailure(ctx, d.id, KindClassify, err)
	}
	var pl classifyPayload
	payloadOf(job, &pl)
	return p.applyClassification(ctx, d, set, res, pl.GaveUp)
}

// classifyInput gathers the text, names, rules and collection candidates. It
// also returns the collection rules the candidates came from, which the answer
// must be resolved against: a rule saved while the model worked has no id in it.
func (p *Pipeline) classifyInput(ctx context.Context, d document) (in classify.Input, set collections.Set, err error) {
	in = classify.Input{Filename: d.filename, SetByPerson: d.bits}
	// Only the pages the prompt shows.
	rows, err := p.DB.R.QueryContext(ctx, `SELECT page, text FROM pages WHERE document_id = ?1
		AND (page IN (SELECT page FROM pages WHERE document_id = ?1 ORDER BY page LIMIT ?2)
		OR page IN (SELECT page FROM pages WHERE document_id = ?1 ORDER BY page DESC LIMIT ?3)) ORDER BY page`,
		d.id, limits.ClassifyHeadPages, limits.ClassifyTailPages)
	if err != nil {
		return in, set, err
	}
	for rows.Next() {
		var pg classify.Page
		if err := rows.Scan(&pg.Number, &pg.Text); err != nil {
			_ = rows.Close()
			return in, set, err
		}
		in.Pages = append(in.Pages, pg)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return in, set, err
	}
	if in.Rules, err = classify.Load(ctx, p.DB); err != nil {
		return in, set, err
	}
	pr, err := p.ownerPrincipal(ctx, d.owner)
	if err != nil {
		return in, set, err
	}
	vis, args := authz.Visible(pr, "d", authz.Live)
	for _, k := range []struct {
		query string
		into  *[]classify.Name
	}{
		{`SELECT x.name, COUNT(d.id) FROM senders x JOIN documents d ON d.sender_id = x.id WHERE ` + vis + ` GROUP BY x.id ORDER BY 2 DESC LIMIT ?`, &in.Taxonomy.Senders},
		{`SELECT x.name, COUNT(d.id) FROM types x JOIN documents d ON d.type_id = x.id WHERE ` + vis + ` GROUP BY x.id ORDER BY 2 DESC LIMIT ?`, &in.Taxonomy.Types},
		{`SELECT x.name, COUNT(d.id) FROM people x JOIN documents d ON d.person_id = x.id WHERE ` + vis + ` GROUP BY x.id ORDER BY 2 DESC LIMIT ?`, &in.Taxonomy.People},
		{`SELECT x.name, COUNT(d.id) FROM tags x JOIN document_tags dt ON dt.tag_id = x.id JOIN documents d ON d.id = dt.document_id WHERE ` + vis + ` GROUP BY x.id ORDER BY 2 DESC LIMIT ?`, &in.Taxonomy.Tags},
	} {
		if *k.into, err = p.names(ctx, k.query, append(slices.Clone(args), namesPerKind)); err != nil {
			return in, set, err
		}
	}
	if set, err = collections.Load(ctx, p.DB); err != nil && !errors.Is(err, collections.ErrNoDefault) {
		return in, set, err
	}
	if d.bits&classify.FieldCollection == 0 {
		doc, err := p.ruleDoc(ctx, d)
		if err != nil {
			return in, set, err
		}
		in.Candidates = set.Candidates(doc)
	}
	return in, set, nil
}

// ruleDoc is what the fixed collection rules see of d.
func (p *Pipeline) ruleDoc(ctx context.Context, d document) (collections.Doc, error) {
	doc := collections.Doc{ReceivedAt: d.receivedAt, BroughtBy: d.owner}
	err := p.DB.R.QueryRowContext(ctx, `SELECT verified_from FROM documents WHERE id = ?`, d.id).Scan(&doc.From)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return doc, err
}

// ownerPrincipal is who the name hints are scoped to: what the document's
// owner may see, so one user's names never reach another's documents. An owner
// who is gone or disabled sees only their own documents.
func (p *Pipeline) ownerPrincipal(ctx context.Context, owner int64) (authz.Principal, error) {
	pr, err := (&auth.Service{DB: p.DB}).PrincipalFor(ctx, owner)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		return authz.Principal{UserID: owner}, nil
	}
	return pr, err
}

func (p *Pipeline) names(ctx context.Context, q string, args []any) ([]classify.Name, error) {
	rows, err := p.DB.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	var out []classify.Name
	for rows.Next() {
		var n classify.Name
		if err := rows.Scan(&n.Name, &n.Uses); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, n)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// applyClassification writes the result in one transaction. It re-reads the
// person-set mask there, so a field a person set while the model worked is
// kept.
func (p *Pipeline) applyClassification(ctx context.Context, d document, set collections.Set, res classify.Result, gaveUp bool) error {
	doc, err := p.ruleDoc(ctx, d)
	if err != nil {
		return err
	}
	err = p.DB.Write(ctx, func(tx *sql.Tx) error {
		var cur struct {
			title, note              string
			date                     sql.NullString
			sender, typ, person, col sql.NullInt64
			bits                     int64
			awaiting                 bool
		}
		err := tx.QueryRowContext(ctx, `SELECT title, note, doc_date, sender_id, type_id, person_id, collection_id, set_by_person, awaiting_rules
			FROM documents WHERE id = ?`, d.id).Scan(&cur.title, &cur.note, &cur.date, &cur.sender, &cur.typ, &cur.person, &cur.col, &cur.bits, &cur.awaiting)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// No rules were put to the model for a collection that is no longer set by hand.
		if d.bits&^classify.Field(cur.bits)&classify.FieldCollection != 0 {
			return errRulesNotAsked
		}
		a := &applier{p: p, ctx: ctx, tx: tx, id: d.id, now: p.Now().Unix()}
		// The mask can lag behind the history, so a person's edit of the date there
		// counts too. A sender's history also holds what Settings did to the list.
		mask := classify.Field(cur.bits)
		if mask&classify.FieldDate == 0 {
			var edited bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field = 'date' AND undone_at IS NULL
				AND (user_id IS NOT NULL OR via_claude = 1))`, d.id).Scan(&edited); err != nil {
				return err
			}
			if edited {
				mask |= classify.FieldDate
			}
		}
		allowed := res.Fields &^ mask

		if allowed&classify.FieldTitle != 0 && res.Title != cur.title {
			if err := a.set("title", "title", res.Title, strJSON(cur.title), strJSON(res.Title)); err != nil {
				return err
			}
		}
		if allowed&classify.FieldNote != 0 && res.Note != cur.note {
			if err := a.set("note", "note", res.Note, strJSON(cur.note), strJSON(res.Note)); err != nil {
				return err
			}
		}
		if allowed&classify.FieldDate != 0 && res.Date != cur.date.String {
			var oldJ any
			if cur.date.Valid {
				oldJ = strJSON(cur.date.String)
			}
			if err := a.set("date", "doc_date", res.Date, oldJ, strJSON(res.Date)); err != nil {
				return err
			}
		}
		// An odd answer only matters when no date that can be true is stored.
		kept := cur.date.Valid && classify.PlausibleDate(cur.date.String, p.Now())
		badDate := res.BadDate && mask&classify.FieldDate == 0 && !kept
		// A date stored by an earlier reading that cannot be true goes.
		if mask&classify.FieldDate == 0 && res.Date == "" && cur.date.Valid && !classify.PlausibleDate(cur.date.String, p.Now()) {
			badDate = true
			if err := a.set("date", "doc_date", nil, strJSON(cur.date.String), nil); err != nil {
				return err
			}
		}
		for _, f := range []struct {
			bit         classify.Field
			field, kind string
			table, col  string
			cur         sql.NullInt64
			name        string
		}{
			{classify.FieldSender, "sender", taxonomy.Sender, "senders", "sender_id", cur.sender, res.Sender},
			{classify.FieldType, "type", taxonomy.Type, "types", "type_id", cur.typ, res.Type},
			{classify.FieldPerson, "person", taxonomy.Person, "people", "person_id", cur.person, res.Person},
		} {
			if allowed&f.bit != 0 {
				if err := a.setRef(f.field, f.kind, f.table, f.col, f.cur, f.name); err != nil {
					return err
				}
			}
		}
		if allowed&classify.FieldTags != 0 {
			if err := a.setTags(res.Tags); err != nil {
				return err
			}
		}
		stays := classify.Field(cur.bits)&classify.FieldCollection != 0
		if !stays && !cur.awaiting {
			if stays, err = rerunByClaude(ctx, tx, d.id); err != nil {
				return err
			}
		}
		if !stays {
			target := set.Resolve(doc, res.MatchedRules)
			if target == 0 && cur.awaiting {
				target = cur.col.Int64
			}
			if target != 0 && (target != cur.col.Int64 || cur.awaiting) && collectionExists(ctx, tx, target) {
				if err := a.setCollection(cur.col, target, cur.awaiting); err != nil {
					return err
				}
			}
		}
		if err := store.Reindex(ctx, tx, []int64{d.id}); err != nil {
			return err
		}
		status, step, reason := "processing", stepFiling, ""
		if res.NeedsLook {
			status, step = "needs_look", fixRetry
			reason = res.Reason
			if reason == "" {
				reason = "The details may be wrong"
			}
			has := mask
			if kept {
				has |= classify.FieldDate
			}
			if a.missing(res, has) {
				step = a.fix
			}
		}
		if badDate {
			status, step, reason = "needs_look", fixDate, "The date on this document could not be used"
		}
		// Unread pages outrank the rest: reading them again redoes the details too.
		unread, err := missedPages(ctx, tx, d.id)
		if err != nil {
			return err
		}
		if len(unread) > 0 {
			status, step, reason = "needs_look", fixRetry, unreadReason(unread)
		}
		blockedAs := 0
		if gaveUp && len(unread) > 0 {
			blockedAs = pagesLeftByAI
		}
		doubts := ""
		if len(res.Doubts) > 0 {
			b, err := json.Marshal(res.Doubts)
			if err != nil {
				return err
			}
			doubts = string(b)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = ?, step = ?, reason = ?, awaiting_rules = 0, ai_blocked = ?, doubts = ?, updated_at = ? WHERE id = ?`,
			status, step, reason, blockedAs, doubts, a.now, d.id); err != nil {
			return err
		}
		// A doubt about what was read, not a missing field or a failed reading.
		// Set on its own: the change of status above would clear it.
		if res.NeedsLook && step == fixRetry && len(unread) == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET doubt = 1 WHERE id = ?`, d.id); err != nil {
				return err
			}
		}
		return p.next(ctx, tx, d.id, KindEmbed, nil)
	})
	if err == nil {
		p.Queue.Wake()
	}
	return err
}

// rerunByClaude reports whether Claude was the last to ask for the document to be
// run again. Entries with no one behind them are Archive's own restarts, which
// carry on what was asked before.
func rerunByClaude(ctx context.Context, tx *sql.Tx, id int64) (yes bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT via_claude FROM history WHERE document_id = ?
		AND field IN ('reread', 'reclassify') AND (user_id IS NOT NULL OR via_claude = 1) ORDER BY id DESC LIMIT 1), 0)`, id).Scan(&yes)
	return yes, err
}

// missedPages lists the pages still to be read. A page leaves the list only
// when it has been read or found blank.
func missedPages(ctx context.Context, tx *sql.Tx, id int64) ([]int, error) {
	var list string
	if err := tx.QueryRowContext(ctx, `SELECT missed_pages FROM documents WHERE id = ?`, id).Scan(&list); err != nil {
		return nil, err
	}
	var pages []int
	return pages, json.Unmarshal([]byte(list), &pages)
}

func setMissedPages(ctx context.Context, tx *sql.Tx, id int64, pages []int) error {
	list := []byte("[]")
	if len(pages) > 0 {
		list, _ = json.Marshal(pages)
	}
	_, err := tx.ExecContext(ctx, `UPDATE documents SET missed_pages = ?1, unread_retried = iif(?1 = '[]', 0, unread_retried) WHERE id = ?2`, string(list), id)
	return err
}

// unreadReason names the pages that could not be read.
func unreadReason(pages []int) string {
	const most = 8
	names := make([]string, 0, most+1)
	for _, n := range pages[:min(len(pages), most)] {
		names = append(names, strconv.Itoa(n))
	}
	if more := len(pages) - most; more > 0 {
		names = append(names, strconv.Itoa(more)+" more")
	}
	if len(names) == 1 {
		return "Page " + names[0] + " could not be read"
	}
	last := len(names) - 1
	return "Pages " + strings.Join(names[:last], ", ") + " and " + names[last] + " could not be read"
}

// collectionExists reports whether a collection chosen from the earlier rule
// set is still there.
func collectionExists(ctx context.Context, tx *sql.Tx, id int64) bool {
	var one int
	return tx.QueryRowContext(ctx, `SELECT 1 FROM collections WHERE id = ?`, id).Scan(&one) == nil
}

// applier writes the changes of one classification and their history.
type applier struct {
	p   *Pipeline
	ctx context.Context
	tx  *sql.Tx
	id  int64
	now int64
	fix string
}

// missing reports whether the model left the date or sender out, and sets fix
// to the field a person can fill in. A field in set, one a person set or one
// already holding a date that can be true, is not missing.
func (a *applier) missing(res classify.Result, set classify.Field) bool {
	switch {
	case res.Date == "" && set&classify.FieldDate == 0:
		a.fix = fixDate
	case res.Sender == "" && set&classify.FieldSender == 0:
		a.fix = fixSender
	default:
		return false
	}
	return true
}

func (a *applier) log(field string, oldJ, newJ any) error {
	_, err := a.tx.ExecContext(a.ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, old, new)
		VALUES (?, ?, NULL, 0, ?, ?, ?)`, a.id, a.now, field, oldJ, newJ)
	return err
}

// set writes a plain column and its history entry.
func (a *applier) set(field, col string, val any, oldJ, newJ any) error {
	if _, err := a.tx.ExecContext(a.ctx, "UPDATE documents SET "+col+" = ? WHERE id = ?", val, a.id); err != nil { //nolint:gosec // columns are fixed by the caller
		return err
	}
	return a.log(field, oldJ, newJ)
}

func (a *applier) name(table string, id sql.NullInt64) (string, error) {
	if !id.Valid {
		return "", nil
	}
	var n string
	err := a.tx.QueryRowContext(a.ctx, "SELECT name FROM "+table+" WHERE id = ?", id.Int64).Scan(&n) //nolint:gosec // tables are fixed by the caller
	return n, err
}

// setRef points a sender, type or person column at the named value, creating
// it when new. A name the taxonomy refuses is skipped.
func (a *applier) setRef(field, kind, table, col string, cur sql.NullInt64, name string) error {
	id, err := taxonomy.Upsert(a.ctx, a.tx, kind, name)
	if errors.Is(err, taxonomy.ErrBadName) {
		return nil
	}
	if err != nil {
		return err
	}
	if cur.Valid && cur.Int64 == id {
		return nil
	}
	oldName, err := a.name(table, cur)
	if err != nil {
		return err
	}
	newJ, _ := json.Marshal(ref{ID: id, Name: name})
	return a.set(field, col, id, refJSON(cur, oldName), string(newJ))
}

func (a *applier) setCollection(cur sql.NullInt64, target int64, waiting bool) error {
	oldName, err := a.name("collections", cur)
	if err != nil {
		return err
	}
	var newName string
	if err := a.tx.QueryRowContext(a.ctx, `SELECT name FROM collections WHERE id = ?`, target).Scan(&newName); err != nil {
		return err
	}
	newJ, _ := json.Marshal(ref{ID: target, Name: newName})
	var oldJ any
	if cur.Valid {
		// Unnamed when nothing moves, so the entry reads as setting the collection.
		if cur.Int64 == target {
			oldName = ""
		}
		b, _ := json.Marshal(ref{ID: cur.Int64, Name: oldName, Waiting: waiting})
		oldJ = string(b)
	}
	return a.set("collection", "collection_id", target, oldJ, string(newJ))
}

func (a *applier) tags() ([]ref, error) {
	//nolint:gosec // a fixed collation name
	rows, err := a.tx.QueryContext(a.ctx, `SELECT t.id, t.name FROM document_tags dt JOIN tags t ON t.id = dt.tag_id
		WHERE dt.document_id = ? ORDER BY t.name COLLATE `+db.Natural+`, t.id`, a.id)
	if err != nil {
		return nil, err
	}
	out := []ref{}
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// setTags replaces the document's tags with the named ones.
func (a *applier) setTags(names []string) error {
	old, err := a.tags()
	if err != nil {
		return err
	}
	next := []ref{}
	for _, n := range names {
		id, err := taxonomy.Upsert(a.ctx, a.tx, taxonomy.Tag, n)
		if errors.Is(err, taxonomy.ErrBadName) {
			continue
		}
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(next, func(r ref) bool { return r.ID == id }) {
			next = append(next, ref{ID: id, Name: n})
		}
	}
	if len(next) == len(old) && !slices.ContainsFunc(next, func(r ref) bool {
		return !slices.ContainsFunc(old, func(o ref) bool { return o.ID == r.ID })
	}) {
		return nil
	}
	if _, err := a.tx.ExecContext(a.ctx, "DELETE FROM document_tags WHERE document_id = ?", a.id); err != nil {
		return err
	}
	for _, t := range next {
		if _, err := a.tx.ExecContext(a.ctx, "INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)", a.id, t.ID); err != nil {
			return err
		}
	}
	if next, err = a.tags(); err != nil {
		return err
	}
	oldJ, _ := json.Marshal(old)
	newJ, _ := json.Marshal(next)
	return a.log("tags", string(oldJ), string(newJ))
}
