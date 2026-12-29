package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/taxonomy"
)

// Local caps: the limits package has none for rules yet.
const (
	maxRules           = 40
	maxRuleText        = 1000
	maxCollectionRules = 100
	maxCollections     = 200
	maxNameLen         = 200
)

// storedRules reads the filing rules in their order.
func storedRules(ctx context.Context, q querier) ([]api.FilingRule, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, text FROM classification_rules ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []api.FilingRule{}
	for rows.Next() {
		var r api.FilingRule
		if err := rows.Scan(&r.ID, &r.Text); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *settingsAPI) getRules(w http.ResponseWriter, r *http.Request) {
	s.answerRules(w, r, 0)
}

// answerRules writes the rules as they stand, and the id of the one just added.
func (s *settingsAPI) answerRules(w http.ResponseWriter, r *http.Request, added int64) {
	rules, err := storedRules(r.Context(), s.DB.R)
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.RulesResponse{Rules: rules, Defaults: classify.Defaults(),
		Max: maxRules, MaxLength: maxRuleText, Version: versionOf(rules), Added: added})
}

// addRule puts one instruction at the top of the list, where it wins over those
// below it.
func (s *settingsAPI) addRule(w http.ResponseWriter, r *http.Request) {
	var req api.AddRuleRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	text := strings.TrimSpace(req.Text)
	switch {
	case text == "":
		settingsFail(w, settingsBad("invalid request"))
		return
	case utf8.RuneCountInString(text) > maxRuleText:
		settingsFail(w, settingsBad("a rule is too long"))
		return
	}
	ctx := r.Context()
	var id int64
	detail := map[string]any{"setting": "rules"}
	release := s.rules.hold()
	defer release()
	var before []string
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		old, err := storedRules(ctx, tx)
		if err != nil {
			return err
		}
		before = ruleTexts(old)
		if req.Version != versionOf(old) {
			return errStale
		}
		if len(old) >= maxRules {
			return settingsConflict("full")
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO classification_rules (position, text)
			SELECT COALESCE(MIN(position), 1) - 1, ? FROM classification_rules`, text)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		filingChanges(detail, old, append([]api.FilingRule{{Text: text}}, old...))
		return err
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, detail)
	s.filingSaved(ctx, before, append([]string{text}, before...), release)
	s.answerRules(w, r, id)
}

// filingSaved does what follows a change of the numbered rules from before to
// after. release lets go of the hold taken ahead of the save.
func (s *settingsAPI) filingSaved(ctx context.Context, before, after []string, release func()) {
	if err := rulecheck.Added(context.WithoutCancel(ctx), s.DB, before, after); err != nil {
		slog.Error("web: mark the rules to check for clashes", "err", err)
	}
	s.prune(ctx, rulecheck.Filing)
	s.pruneOffers(ctx)
	release()
	s.rules.look()
	s.wakeRuns()
}

func (s *settingsAPI) putRules(w http.ResponseWriter, r *http.Request) {
	var req api.RulesRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	next := make([]api.FilingRule, 0, len(req.Rules))
	for _, rule := range req.Rules {
		if rule.Text = strings.TrimSpace(rule.Text); rule.Text != "" {
			next = append(next, rule)
		}
	}
	if len(next) > maxRules {
		settingsFail(w, settingsBad("too many rules"))
		return
	}
	for _, rule := range next {
		if utf8.RuneCountInString(rule.Text) > maxRuleText {
			settingsFail(w, settingsBad("a rule is too long"))
			return
		}
	}
	ctx := r.Context()
	detail := map[string]any{"setting": "rules"}
	// No check may forget the old pairs before the save has been told of them.
	release := s.rules.hold()
	defer release()
	var before []string
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		old, err := storedRules(ctx, tx)
		if err != nil {
			return err
		}
		before = ruleTexts(old)
		if req.Version != versionOf(old) {
			return errStale
		}
		// A body with no list at all is not a request to empty it.
		if req.Rules == nil {
			return settingsBad("invalid request")
		}
		unsent := map[int64]bool{}
		for _, rule := range old {
			unsent[rule.ID] = true
		}
		// Blank ones count too: their ids must be as good as any other's.
		for _, rule := range req.Rules {
			if rule.ID == 0 {
				continue
			}
			if !unsent[rule.ID] {
				return settingsBad("unknown rule")
			}
			delete(unsent, rule.ID)
		}
		filingChanges(detail, old, next)
		if _, err := tx.ExecContext(ctx, `DELETE FROM classification_rules`); err != nil {
			return err
		}
		// New ones go in last, so that none takes the id of a rule still to be written.
		for _, fresh := range []bool{false, true} {
			for i, rule := range next {
				if (rule.ID == 0) != fresh {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO classification_rules (id, position, text) VALUES (NULLIF(?, 0), ?, ?)`, rule.ID, i, rule.Text); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, detail)
	s.filingSaved(ctx, before, ruleTexts(next), release)
	s.getRules(w, r)
}

// seesEverything reports whether p views every collection.
func seesEverything(p authz.Principal) bool { return p.AllCollections && p.Has(authz.View) }

// clearingTrash says what clears a collection's Trash, offering p only what p can do.
func clearingTrash(p authz.Principal, them string) string {
	var can []string
	if p.Has(authz.Restore) && p.Has(authz.Edit) {
		can = append(can, "put "+them+" back and move "+them)
	}
	if p.Has(authz.EmptyTrash) {
		can = append(can, "empty the Trash")
	}
	if !p.Has(authz.View) || len(can) == 0 {
		return "someone who can put " + them + " back and move " + them + ", or empty the Trash, has to do it"
	}
	return strings.Join(can, ", or ")
}

// errPartialSight refuses a change that could reach what the caller cannot see.
var errPartialSight = &apiErr{http.StatusConflict, "There may be files you cannot see, so only someone who sees every collection can do this."}

// visibleDocs is a condition on documents p may see, live or trashed, with its
// arguments; alias is the documents table's alias.
func visibleDocs(p authz.Principal, alias string) (string, []any) {
	live, la := authz.Visible(p, alias, authz.Live)
	trash, ta := authz.Visible(p, alias, authz.InTrash)
	return "(" + live + " OR " + trash + ")", append(la, ta...)
}

// errStale refuses a save that could undo what was changed after its sender read
// it. Its answer is marked "stale", by which the pages know it from other refusals.
var errStale = &apiErr{http.StatusConflict, "This has changed since it was read, so nothing was saved. Read it again, then send your change with the version you get."}

// versionOf stands for what was read, so that a save can say which state it started from.
func versionOf(v any) string {
	b, _ := json.Marshal(v) // strings, numbers and booleans only
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// filingVersion stands for what p is shown of the collections: the default, the
// names, and for someone who sees every one, their rules and who sees them.
func filingVersion(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, p authz.Principal) (string, error) {
	rows, err := q.QueryContext(ctx, `SELECT 'c', id, name, is_default FROM collections
		UNION ALL SELECT 'g', collection_id, '', group_id FROM group_collections
		UNION ALL SELECT 'r', collection_id, kind || ' ' || value, position FROM collection_rules
		ORDER BY 1, 4, 2, 3`)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var state []any
	for rows.Next() {
		var of, text string
		var id, extra int64
		if err := rows.Scan(&of, &id, &text, &extra); err != nil {
			return "", err
		}
		if !p.AllCollections && (of != "c" || !slices.Contains(p.Collections, id)) {
			continue
		}
		state = append(state, of, id, text, extra)
	}
	return versionOf(state), rows.Err()
}

// collectionsResponse lists the collections p may see; admins also get who sees
// each and how many of its documents they can see.
func (s *settingsAPI) collectionsResponse(ctx context.Context, p authz.Principal) (api.CollectionsResponse, error) {
	out := api.CollectionsResponse{Collections: []api.Collection{}}
	// Read first: a change made while the rest is read then refuses the next save.
	version, err := filingVersion(ctx, s.DB.R, p)
	if err != nil {
		return out, err
	}
	out.Version = version
	seenBy := map[int64][]string{}
	docs, binned := map[int64]int{}, map[int64]int{}
	if p.Admin() {
		rows, err := s.DB.R.QueryContext(ctx, `SELECT c.id, g.name FROM collections c JOIN groups g
			ON g.all_collections = 1 OR EXISTS (SELECT 1 FROM group_collections gc WHERE gc.group_id = g.id AND gc.collection_id = c.id)
			ORDER BY c.id, g.name COLLATE `+db.Natural)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var id int64
			var n string
			if err := rows.Scan(&id, &n); err != nil {
				_ = rows.Close()
				return out, err
			}
			seenBy[id] = append(seenBy[id], n)
		}
		if err := rows.Close(); err != nil {
			return out, err
		}
		// Without View the caller may see no document, so none are counted for them.
		if p.Has(authz.View) {
			vis, vargs := visibleDocs(p, "d")
			drows, err := s.DB.R.QueryContext(ctx, `SELECT d.collection_id, count(*) FILTER (WHERE d.trashed_at IS NULL), count(d.trashed_at) FROM documents d WHERE `+vis+` GROUP BY d.collection_id`, vargs...) //nolint:gosec // vis is built by authz.Visible
			if err != nil {
				return out, err
			}
			for drows.Next() {
				var id int64
				var n, trashed int
				if err := drows.Scan(&id, &n, &trashed); err != nil {
					_ = drows.Close()
					return out, err
				}
				docs[id] = n
				if taxonomy.SeesTrash(p) {
					binned[id] = trashed
				}
			}
			if err := drows.Close(); err != nil {
				return out, err
			}
		}
	}
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, name, is_default FROM collections ORDER BY name COLLATE `+db.Natural)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	mine := map[int64]bool{}
	for _, c := range p.Collections {
		mine[c] = true
	}
	for rows.Next() {
		var c api.Collection
		var def bool
		if err := rows.Scan(&c.ID, &c.Name, &def); err != nil {
			return out, err
		}
		if !p.AllCollections && !mine[c.ID] {
			continue
		}
		if def {
			out.DefaultID = c.ID
		}
		c.SeenBy, c.Documents, c.InTrash = seenBy[c.ID], docs[c.ID], binned[c.ID]
		if c.SeenBy == nil {
			c.SeenBy = []string{}
		}
		out.Collections = append(out.Collections, c)
	}
	return out, rows.Err()
}

func (s *settingsAPI) getCollections(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !p.Has(authz.View) && !p.Admin() {
		Error(w, http.StatusForbidden, "not allowed")
		return
	}
	out, err := s.collectionsResponse(r.Context(), p)
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) putCollections(w http.ResponseWriter, r *http.Request) {
	var req api.CollectionsRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	if len(req.Collections) == 0 || len(req.Collections) > maxCollections {
		settingsFail(w, settingsBad("a household needs between 1 and 200 collections"))
		return
	}
	names := map[string]bool{}
	kept := map[int64]bool{}
	for i := range req.Collections {
		c := &req.Collections[i]
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" || len(c.Name) > maxNameLen || names[strings.ToLower(c.Name)] {
			settingsFail(w, settingsBad("each collection needs its own name"))
			return
		}
		names[strings.ToLower(c.Name)] = true
		kept[c.ID] = true
	}
	ctx := r.Context()
	p, _ := PrincipalFrom(ctx)
	maySee := func(id int64) bool { return p.AllCollections || slices.Contains(p.Collections, id) }
	vis, vargs := visibleDocs(p, "d")
	var added, removed, renamed, newDefault []logCollection
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if req.Version != "" {
			now, err := filingVersion(ctx, tx, p)
			if err != nil {
				return err
			}
			if now != req.Version {
				return errStale
			}
		}
		//nolint:gosec // vis is built by authz.Visible
		query := `SELECT c.id, c.name, c.is_default, (SELECT count(*) FROM documents d WHERE d.collection_id = c.id AND d.trashed_at IS NULL AND ` + vis + `),
			(SELECT count(*) FROM documents d WHERE d.collection_id = c.id AND d.trashed_at IS NOT NULL AND ` + vis + `) FROM collections c`
		rows, err := tx.QueryContext(ctx, query, append(slices.Clone(vargs), vargs...)...)
		if err != nil {
			return err
		}
		existing, binned := map[int64]int{}, map[int64]int{}
		exName := map[int64]string{}
		var oldDefault int64
		for rows.Next() {
			var id int64
			var n string
			var def bool
			var docs, trashed int
			if err := rows.Scan(&id, &n, &def, &docs, &trashed); err != nil {
				_ = rows.Close()
				return err
			}
			if def {
				oldDefault = id
			}
			existing[id], binned[id], exName[id] = docs, trashed, n
		}
		if err := rows.Close(); err != nil {
			return err
		}
		// Somebody who does not see them all gets one answer for every id that is not
		// theirs, and nothing about a collection they cannot see changes.
		for _, c := range req.Collections {
			if c.ID == 0 {
				continue
			}
			if _, ok := existing[c.ID]; ok && maySee(c.ID) {
				continue
			}
			if !p.AllCollections {
				return errNeedsAllCollections
			}
			return settingsBad("unknown collection")
		}
		// Only a new or changed name is held to this, so a pair already there can still be saved.
		for i, c := range req.Collections {
			old := exName[c.ID]
			if c.Name == old {
				continue
			}
			for j, o := range req.Collections {
				if i != j && db.Clash(o.Name, old, c.Name) {
					return settingsBad("each collection needs its own name")
				}
			}
			for id, n := range exName {
				if !maySee(id) && db.Clash(n, old, c.Name) {
					return settingsBad("that name can't be used")
				}
			}
		}
		// A default the caller cannot see reads as 0, which leaves it where it is.
		if req.DefaultID == 0 && !maySee(oldDefault) {
			req.DefaultID = oldDefault
		} else if !maySee(req.DefaultID) {
			return errNeedsAllCollections
		}
		if !seesEverything(p) && req.DefaultID != oldDefault {
			return sightRefusal(p, errNeedsAllCollections)
		}
		if _, ok := existing[req.DefaultID]; !ok || !kept[req.DefaultID] && maySee(req.DefaultID) {
			return settingsBad("the default must be one of the collections")
		}
		for id, n := range exName {
			if !maySee(id) && names[strings.ToLower(n)] {
				return settingsBad("that name can't be used")
			}
		}
		for id, docs := range existing {
			if kept[id] || !maySee(id) {
				continue
			}
			if !seesEverything(p) {
				return sightRefusal(p, errNeedsAllCollections)
			}
			if docs > 0 {
				return settingsConflict(exName[id] + " still has documents; move them first")
			}
			if n := binned[id]; n > 0 {
				what, them := "documents", "them"
				if taxonomy.SeesTrash(p) {
					what = plural(n, "document", "documents")
					if n == 1 {
						them = "it"
					}
				}
				return settingsConflict(exName[id] + " still has " + what + " in Trash; " + clearingTrash(p, them))
			}
			if req.Version == "" { // it may have been made since the caller read the list
				return errStale
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM collections WHERE id = ?`, id); err != nil {
				if strings.Contains(err.Error(), "FOREIGN KEY") {
					return settingsConflict(exName[id] + " cannot be removed yet")
				}
				return err
			}
			removed = append(removed, logCollection{ID: id, Name: exName[id]})
		}
		// Park names first so a swap of two names does not collide.
		for _, c := range req.Collections {
			if c.ID != 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE collections SET name = ? WHERE id = ?`, "\x00"+strconv.FormatInt(c.ID, 10), c.ID); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE collections SET is_default = 0`); err != nil {
			return err
		}
		for _, c := range req.Collections {
			if c.ID != 0 {
				_, err = tx.ExecContext(ctx, `UPDATE collections SET name = ? WHERE id = ?`, c.Name, c.ID)
				if c.Name != exName[c.ID] {
					renamed = append(renamed, logCollection{ID: c.ID, Name: c.Name, From: exName[c.ID]})
				}
				if c.ID == req.DefaultID && c.ID != oldDefault {
					newDefault = []logCollection{{ID: c.ID, Name: c.Name}}
				}
			} else {
				var res sql.Result
				res, err = tx.ExecContext(ctx, `INSERT INTO collections (id, name)
					VALUES ((SELECT last + 1 FROM ids_used WHERE tbl = 'collections'), ?)`, c.Name)
				if err == nil {
					var id int64
					id, err = res.LastInsertId()
					added = append(added, logCollection{ID: id, Name: c.Name})
				}
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE collections SET is_default = 1 WHERE id = ?`, req.DefaultID); err != nil {
			return err
		}
		// Removing a collection removes its rules.
		return collections.ReleaseWaiting(ctx, tx, s.now())
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "collections", "added_collections": added,
		"removed_collections": removed, "renamed_collections": renamed, "default_collection": newDefault})
	s.getCollections(w, r)
}

var ruleKinds = map[string]string{"recipient": collections.ReceivedAt, "uploader": collections.BroughtBy, "ai": collections.AI, "sender": collections.Sender}

func (s *settingsAPI) getCollectionRules(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	version, err := filingVersion(r.Context(), s.DB.R, p)
	if err != nil {
		settingsFail(w, err)
		return
	}
	rows, err := s.DB.R.QueryContext(r.Context(), `SELECT r.kind, r.value, c.id, c.name, COALESCE(u.id, CAST(r.value AS INTEGER)), COALESCE(u.name, ''), COALESCE(u.disabled, 1)
		FROM collection_rules r JOIN collections c ON c.id = r.collection_id
		LEFT JOIN users u ON r.kind = 'brought_by' AND CAST(u.id AS TEXT) = r.value
		ORDER BY r.position, r.id`)
	if err != nil {
		settingsFail(w, err)
		return
	}
	defer func() { _ = rows.Close() }()
	out := api.CollectionRulesResponse{Rules: []api.CollectionRule{}, Version: version}
	for rows.Next() {
		var kind, value, cname, uname string
		var cid, uid int64
		var removed bool
		if err := rows.Scan(&kind, &value, &cid, &cname, &uid, &uname, &removed); err != nil {
			settingsFail(w, err)
			return
		}
		if !p.AllCollections && !slices.Contains(p.Collections, cid) {
			continue
		}
		cr := api.CollectionRule{Collection: api.Ref{ID: cid, Name: cname}}
		switch kind {
		case collections.ReceivedAt:
			cr.Kind, cr.Value = "recipient", value
		case collections.BroughtBy:
			cr.Kind, cr.User, cr.UserRemoved = "uploader", &api.Ref{ID: uid, Name: uname}, removed
		case collections.Sender:
			cr.Kind, cr.Value = "sender", value
		default:
			cr.Kind, cr.Value = "ai", value
		}
		out.Rules = append(out.Rules, cr)
	}
	if err := rows.Err(); err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) putCollectionRules(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !seesEverything(p) {
		settingsFail(w, sightRefusal(p, errNeedsAllCollections))
		return
	}
	var req api.CollectionRulesRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	if len(req.Rules) > maxCollectionRules {
		settingsFail(w, settingsBad("too many rules"))
		return
	}
	ctx := r.Context()
	var rows []ruleRow
	for _, in := range req.Rules {
		kind, ok := ruleKinds[in.Kind]
		if !ok {
			settingsFail(w, settingsBad("unknown rule kind"))
			return
		}
		value := strings.TrimSpace(in.Value)
		if kind == collections.BroughtBy {
			if u, err := s.Auth.GetUser(ctx, in.UserID); err != nil || u.Disabled {
				settingsFail(w, settingsBad("unknown user"))
				return
			}
			value = strconv.FormatInt(in.UserID, 10)
		} else if value == "" || len(value) > maxRuleText {
			settingsFail(w, settingsBad("a rule needs a value"))
			return
		}
		if kind == collections.ReceivedAt {
			value = strings.ToLower(value)
			// Mail is matched on one whole address. A rule stored before may stay.
			if !validSender(value) || strings.HasPrefix(value, "*@") {
				var stored bool
				if err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM collection_rules WHERE kind = ? AND value = ?)`, kind, value).Scan(&stored); err != nil {
					settingsFail(w, err)
					return
				}
				if !stored {
					settingsFail(w, settingsBad(fmt.Sprintf(`"%s" would never match; use one whole address mail arrives at, such as name@example.com`, strings.TrimSpace(in.Value))))
					return
				}
			}
		}
		if kind == collections.Sender {
			value = strings.ToLower(value)
			if strings.HasPrefix(value, "@") {
				value = "*" + value
			}
			if !validSender(value) {
				settingsFail(w, settingsBad(fmt.Sprintf(`the sender rule "%s" is not an address; use name@example.com, or *@example.com for a whole domain`, strings.TrimSpace(in.Value))))
				return
			}
		}
		if ok, err := s.collectionsExist(ctx, []int64{in.CollectionID}); err != nil {
			settingsFail(w, err)
			return
		} else if !ok {
			settingsFail(w, settingsBad("unknown collection"))
			return
		}
		rows = append(rows, ruleRow{kind, value, in.CollectionID})
	}
	detail := map[string]any{"setting": "collection_rules"}
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if req.Version != "" {
			now, err := filingVersion(ctx, tx, p)
			if err != nil {
				return err
			}
			if now != req.Version {
				return errStale
			}
		} else if err := keepsEveryRule(ctx, tx, rows); err != nil {
			return err
		}
		if err := collectionRuleChanges(ctx, tx, detail, rows); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_rules`); err != nil {
			return err
		}
		for i, rw := range rows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (?, ?, ?, ?)`, i, rw.kind, rw.value, rw.collection); err != nil {
				return err
			}
		}
		return collections.ReleaseWaiting(ctx, tx, s.now())
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, detail)
	s.pruneAdvice(ctx, rulecheck.Collection)
	s.rules.look()
	s.getCollectionRules(w, r)
}

type ruleRow struct {
	kind, value string
	collection  int64
}

// keepsEveryRule refuses a list that leaves a stored rule out. A rule about a
// removed person is not asked for: it cannot be sent back.
func keepsEveryRule(ctx context.Context, tx *sql.Tx, next []ruleRow) error {
	sent := map[ruleRow]int{}
	for _, r := range next {
		sent[r]++
	}
	rows, err := tx.QueryContext(ctx, `SELECT kind, value, collection_id FROM collection_rules WHERE kind <> ?
		OR value IN (SELECT CAST(id AS TEXT) FROM users WHERE disabled = 0)`, collections.BroughtBy)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r ruleRow
		if err := rows.Scan(&r.kind, &r.value, &r.collection); err != nil {
			return err
		}
		if sent[r] == 0 {
			return errStale
		}
		sent[r]--
	}
	return rows.Err()
}
