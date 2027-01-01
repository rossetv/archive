package pipeline

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/authz/system"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/health"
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
	// Before anything is paid for, and before a key is asked for.
	if p.Copies != nil {
		if held, err := p.Copies.Arrived(ctx, d.id); err != nil || held {
			return err
		}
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
	in, set, err := p.classifyInput(ctx, d, "")
	if err != nil {
		return err
	}
	if blank(in.Pages) {
		return p.needsLook(ctx, d.id, "No text to classify", fixRetry)
	}
	// Where the provider refuses the household's form, the document is filed
	// without the added attributes, which are then asked for one at a time.
	full := in.Attributes
	later := false
	if hasAdded(full) {
		refused, err := p.formRefused(ctx, cfg.Classify, full)
		if err != nil {
			return err
		}
		if refused {
			in.Attributes, later = classify.Base(full), true
		}
	}
	var res classify.Result
	refusedNow := false
	ask := func() (err error) {
		res, err = classify.Classify(ctx, c, cfg.Classify.Model, in)
		return err
	}
	pr, err := p.ownerPrincipal(ctx, d.owner)
	if err != nil {
		return err
	}
	// The first call is given the names of when it starts: of many papers that
	// wait for one, most would otherwise know none of those made meanwhile.
	var last lastIDs
	askFirst := func() (err error) {
		// Before the names are read: one made in between counts as made since.
		if last, err = p.lastIDs(ctx); err != nil {
			return err
		}
		if in.Names, err = p.namesFor(ctx, in.Attributes, "", pr, nil); err != nil {
			return err
		}
		if in.Earlier, err = p.earlier(ctx, pr, d, full, in.Pages); err != nil {
			return err
		}
		return ask()
	}
	used := func() {
		p.used(ctx, ai.Provider(cfg.Classify.Provider), cfg.Classify.Model, "filing", classify.FillAsk(in).Bytes(), res.Usage)
	}
	held := false
	// How the last call for a new name ended: where it failed, the first answer
	// is written and nameOnce says nothing, but the provider's fault is told.
	var again error
	defer func() {
		if held {
			p.naming.end()
		}
	}()
	// All calls in one report, so that only the outcome counts towards the
	// provider's health.
	err = p.reportCalls(ctx, d.id, cfg, cfg.Classify.Provider, c, func() error {
		err := p.request(ctx, cfg.Classify.Provider, d.id, askFirst)
		if hasAdded(in.Attributes) && badRequest(err) {
			in.Attributes = classify.Base(full)
			err = p.request(ctx, cfg.Classify.Provider, d.id, askFirst)
			refusedNow = err == nil
		}
		if err != nil {
			return err
		}
		used()
		held, err = p.nameOnce(ctx, cfg.Classify.Provider, d, last, &in, &res, func() error {
			again = ask()
			if again == nil {
				used()
			}
			return again
		})
		return err
	})
	if err == nil && again != nil {
		_ = p.reportCalls(ctx, d.id, cfg, cfg.Classify.Provider, c, func() error { return again })
	}
	if err != nil {
		return p.aiFailure(ctx, d.id, KindClassify, err)
	}
	if hasAdded(in.Attributes) && p.Health != nil {
		p.Health.Forget(health.Attributes)
	}
	var pl classifyPayload
	payloadOf(job, &pl)
	if err := p.applyClassification(ctx, d, set, in.Attributes, res, pl.GaveUp, later || refusedNow); err != nil {
		return err
	}
	if refusedNow {
		p.tryForm(ctx, true)
	}
	return nil
}

func blank(pages []classify.Page) bool {
	return !slices.ContainsFunc(pages, func(pg classify.Page) bool { return strings.TrimSpace(pg.Text) != "" })
}

// classifyInput gathers the text, attributes, names, rules and collection
// candidates, for all the attributes that are on or, with only, for that one. It
// also returns the collection rules the candidates came from, which the answer
// must be resolved against: a rule saved while the model worked has no id in it.
func (p *Pipeline) classifyInput(ctx context.Context, d document, only string) (in classify.Input, set collections.Set, err error) {
	in = classify.Input{Filename: d.filename, SetByPerson: d.bits, Now: p.Now(), Only: only}
	// Only what the prompt may show, which for a paper of hundreds of pages is not
	// all of it: the first and last pages with text, and those from the front
	// until there is surely enough.
	rows, err := p.DB.R.QueryContext(ctx, `SELECT page, substr(text, 1, ?2) FROM (
		SELECT page, text, row_number() OVER (ORDER BY page) AS n, row_number() OVER (ORDER BY page DESC) AS back,
			sum(min(length(text), ?2)) OVER (ORDER BY page) - min(length(text), ?2) AS before
		FROM pages WHERE document_id = ?1 AND trim(text, ' ' || char(9, 10, 11, 12, 13)) <> '')
		WHERE n <= ?3 OR back <= ?4 OR before < 2 * ?2 ORDER BY page`,
		d.id, classify.MaxTextChars, limits.ClassifyHeadPages, limits.ClassifyTailPages)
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
	if in.Attributes, err = attributes.Load(ctx, p.DB.R); err != nil {
		return in, set, err
	}
	if in.Names, err = p.namesFor(ctx, in.Attributes, only, pr, nil); err != nil {
		return in, set, err
	}
	text, err := readText(ctx, p.DB.R, d.id)
	if err != nil {
		return in, set, err
	}
	if _, in.KnownIDs, err = accountCases(ctx, p.DB.R, in.Attributes, text); err != nil {
		return in, set, err
	}
	hand, err := addedByHand(ctx, p.DB.R, d.id)
	if err != nil {
		return in, set, err
	}
	in.ByHand = slices.Collect(maps.Keys(hand))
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

// addedByHand are the keys of the added attributes a person set on a document.
func addedByHand(ctx context.Context, q db.Queryer, id int64) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.key FROM document_by_hand h JOIN attributes a ON a.id = h.attribute_id WHERE h.document_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	keys := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys[key] = true
	}
	return keys, rows.Err()
}

// fieldOf is the bit of the person-set mask for the title, the date and each of the five.
var fieldOf = map[string]classify.Field{
	"title": classify.FieldTitle, "date": classify.FieldDate,
	"sender": classify.FieldSender, "type": classify.FieldType, "person": classify.FieldPerson,
	"tag": classify.FieldTags, "note": classify.FieldNote,
}

// applyClassification writes the result in one transaction. It re-reads the
// attributes and what a person set there, so what was turned off, deleted or set
// by hand while the model worked is left alone. sent are the attributes the
// model was asked for; with fillLater the added ones are queued to be filled.
func (p *Pipeline) applyClassification(ctx context.Context, d document, set collections.Set, sent attributes.Set, res classify.Result, gaveUp, fillLater bool) error {
	doc, err := p.ruleDoc(ctx, d)
	if err != nil {
		return err
	}
	owner, err := p.ownerPrincipal(ctx, d.owner)
	if err != nil {
		return err
	}
	digital, known, err := p.lookAtOrigin(ctx, d)
	if err != nil {
		return err
	}
	err = p.DB.Write(ctx, func(tx *sql.Tx) error {
		var cur struct {
			title, note      string
			date             sql.NullString
			sender, typ, col sql.NullInt64
			bits             int64
			awaiting, held   bool
		}
		err := tx.QueryRowContext(ctx, `SELECT title, note, doc_date, sender_id, type_id, collection_id, set_by_person, awaiting_rules, held
			FROM documents WHERE id = ?`, d.id).Scan(&cur.title, &cur.note, &cur.date, &cur.sender, &cur.typ, &cur.col, &cur.bits, &cur.awaiting, &cur.held)
		// One that began to wait during the call is not filed.
		if errors.Is(err, sql.ErrNoRows) || err == nil && cur.held {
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
			edited, err := dateEdited(ctx, tx, d.id)
			if err != nil {
				return err
			}
			if edited {
				mask |= classify.FieldDate
			}
		}
		have, err := attributes.Load(ctx, tx)
		if err != nil {
			return err
		}
		byHand, err := addedByHand(ctx, tx, d.id)
		if err != nil {
			return err
		}
		stays := classify.Field(cur.bits)&classify.FieldCollection != 0
		if !stays && !cur.awaiting {
			if stays, err = rerunByClaude(ctx, tx, d.id); err != nil {
				return err
			}
		}
		var target int64
		if !stays {
			target = set.Resolve(doc, res.MatchedRules)
			if target == 0 && cur.awaiting {
				target = cur.col.Int64
			}
			if target == cur.col.Int64 && !cur.awaiting || target != 0 && !collectionExists(ctx, tx, target) {
				target = 0
			}
		}
		collection := cmp.Or(target, cur.col.Int64)
		applies := func(key string) bool {
			a, ok := have.ByKey(key)
			return ok && a.On() && a.Applies(collection)
		}
		text, err := readText(ctx, tx, d.id)
		if err != nil {
			return err
		}
		cases, _, err := accountCases(ctx, tx, have, text)
		if err != nil {
			return err
		}
		unsure := map[string]bool{}           // the accounts the model doubted
		passed := map[string]classify.Doubt{} // and what it said of those let go here
		res.Doubts = slices.DeleteFunc(res.Doubts, func(q classify.Doubt) bool {
			// A doubt whose other answers are the same account written another way is none.
			if q.Value != "" && len(q.Others) > 0 && slices.ContainsFunc(cases, func(c accountCase) bool { return c.x.Key == q.Field }) &&
				len(oneEach(offeredIDs(q))) == 1 {
				return true
			}
			unsure[q.Field] = true
			// The one known account a document prints is its account, whatever the model doubted.
			known := slices.ContainsFunc(cases, func(c accountCase) bool {
				return c.x.Key == q.Field && len(c.known) == 1 && !c.elsewhere(res.Values[q.Field].IDs)
			})
			if known {
				passed[q.Field] = q
			}
			return known
		})
		// An odd answer only matters when no date that can be true is stored.
		kept := cur.date.Valid && classify.PlausibleDate(cur.date.String, p.Now())
		noDate := res.Date == "" && mask&classify.FieldDate == 0 && !kept
		res.Undated = noDate
		// A date stored by an earlier reading that cannot be true goes.
		impossible := noDate && cur.date.Valid
		res.BadDate = res.BadDate || impossible
		byPerson := func(key string) bool { return byHand[key] || mask&fieldOf[key] != 0 }
		res.Settle(applies, byPerson)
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
		badDate := res.BadDate && noDate
		if impossible {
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
		} {
			if allowed&f.bit != 0 {
				if err := a.setRef(f.field, f.kind, f.table, f.col, f.cur, f.name); err != nil {
					return err
				}
			}
		}
		if allowed&classify.FieldTags != 0 {
			if err := a.setList(taxonomy.Tag, "tags", res.Tags); err != nil {
				return err
			}
		}
		if allowed&classify.FieldPerson != 0 {
			if err := a.setList(taxonomy.Person, "person", res.People); err != nil {
				return err
			}
		}
		if target != 0 {
			if err := a.setCollection(cur.col, target, cur.awaiting); err != nil {
				return err
			}
		}
		for _, x := range have {
			v, ok := res.Values[x.Key]
			if ok && x.Kind != attributes.ID && sent.On(x.Key) && applies(x.Key) && !byHand[x.Key] {
				if err := a.setValue(x, v); err != nil {
					return err
				}
			}
		}
		cases = slices.DeleteFunc(cases, func(c accountCase) bool {
			return !sent.On(c.x.Key) || !applies(c.x.Key) || byHand[c.x.Key]
		})
		// Read before the sender's row is written: it tells what is sure now.
		before, err := store.ReadUnsure(ctx, tx, d.id)
		if err != nil {
			return err
		}
		filed := map[string]bool{} // the accounts filed without doubt
		sure := func(key string) bool {
			if byPerson(key) {
				return false
			}
			if x, ok := have.ByKey(key); ok && x.Kind == attributes.ID {
				return filed[key]
			}
			return res.Holds(key) && !res.Doubted(key)
		}
		// What is left empty loses what an earlier reading was unsure of, as History says.
		// Before the accounts: a sender left empty no longer counts for them.
		open, err := openQuestions(ctx, tx, d.id)
		if err != nil {
			return err
		}
		left, err := a.emptyDetails(have, res.Empty, slices.Concat(before.Guessed, open))
		if err != nil {
			return err
		}
		// The accounts go by the sender, which teaches them nothing where it is a guess.
		senderRow := store.Unsure{}
		switch {
		case slices.Contains(res.Guessed, "sender"):
			senderRow.Guessed = []string{"sender"}
		case slices.Contains(left, "sender"):
			senderRow.Empty = []string{"sender"}
		case sure("sender"):
			senderRow.Sure = []string{"sender"}
		}
		if err := store.SetUnsure(ctx, tx, d.id, senderRow); err != nil {
			return err
		}
		senderOn := have.On("sender") && len(senderRow.Guessed) == 0
		// Now that the sender is known. No other number competes with one that stands
		// where a person showed it, and no doubt about it is left.
		placed := map[string]choice{}
		for _, c := range cases {
			pick, err := a.placed(c.x, senderOn)
			if err != nil {
				return err
			}
			if pick.id != "" {
				placed[c.x.Key] = pick
			}
		}
		if len(placed) > 0 {
			res.Without(func(key string) bool { return placed[key].id != "" }, applies, byPerson)
		}
		unread, err := missedPages(ctx, tx, d.id)
		if err != nil {
			return err
		}
		if len(unread) > 0 {
			accepted, err := store.PagesAccepted(ctx, tx, d.id, store.UnreadReason(unread))
			if err != nil {
				return err
			}
			if accepted {
				unread = nil
			}
		}
		// A missing sender holds a document only where it would be asked about.
		sender, ok := have.ByKey("sender")
		noSender := res.Sender == "" && mask&classify.FieldSender == 0 && ok && applies("sender") && sender.Unsure == attributes.AskMe
		// askable reports whether the document has nothing else to answer over a low
		// reading. Beside another question an account left empty could be passed over.
		askable := func() bool {
			step, _ := waitsOn(res, noSender)
			return res.Low && len(res.Doubts) == 0 && step == fixRetry && !badDate && len(unread) == 0
		}
		var guessed, empty []string // the accounts among them
		for _, c := range cases {
			key := c.x.Key
			if pick, ok := placed[key]; ok {
				if err := a.setAccount(c.x, pick); err != nil {
					return err
				}
				filed[key] = true
				continue
			}
			i := slices.IndexFunc(res.Doubts, func(q classify.Doubt) bool { return q.Field == key })
			var doubted *classify.Doubt
			if i >= 0 {
				doubted = &res.Doubts[i]
			} else if j := slices.IndexFunc(res.Unasked, func(q classify.Doubt) bool { return q.Field == key }); j >= 0 {
				doubted = &res.Unasked[j]
			}
			pick, why, offers, err := a.account(c, text, res.Values[key], doubted, unsure[key], senderOn, owner)
			if err != nil {
				return err
			}
			if q, ok := passed[key]; ok && why == "" && c.x.Unsure == attributes.AskMe && askable() {
				if either := c.either(pick, res.Values[key].IDs, q, text); len(either) > 1 {
					why, offers = whyWaits(res.Reason, cmp.Or(q.Why, reasonUnsure)), either
				}
			}
			switch {
			case why == "" && pick.id != "":
				err = a.setAccount(c.x, pick)
				filed[key] = true
			case why != "" && c.x.Unsure == attributes.Guess:
				pick, err = a.guessAccount(c, text, res.Values[key], doubted != nil && doubted.WrongID, why, offers, senderOn, owner)
				if err != nil {
					return err
				}
				if pick.id != "" {
					guessed = append(guessed, key)
				} else {
					empty = append(empty, key)
				}
				err = a.putAccount(c.x, pick, true)
			case why != "" && c.x.Unsure == attributes.AskMe && len(offers) > 0:
				// Empty while it waits, and no account is made.
				err = a.setAccount(c.x, choice{})
				if i >= 0 {
					res.Doubts[i] = accountDoubt(key, why, offers)
				} else {
					res.Doubts = append(res.Doubts, accountDoubt(key, why, offers))
				}
				res.NeedsLook = true
			}
			if err != nil {
				return err
			}
		}
		u := store.Unsure{Guessed: slices.Concat(res.Guessed, guessed), Empty: slices.Concat(left, empty)}
		for _, key := range before.Guessed {
			if !slices.Contains(u.Guessed, key) && !slices.Contains(u.Empty, key) && sure(key) {
				u.Sure = append(u.Sure, key)
			}
		}
		// Before the date order is settled, which goes by these rows.
		if err := store.SetUnsure(ctx, tx, d.id, u); err != nil {
			return err
		}
		if err := store.LogUnsure(ctx, tx, d.id, u, a.now); err != nil {
			return err
		}
		// Once the collection is settled: Origin may apply only in some.
		if known {
			if err := a.setOrigin(digital); err != nil {
				return err
			}
		}
		if fillLater {
			for _, x := range have {
				if isFive(x) || x.ByArchive() || !applies(x.Key) || byHand[x.Key] {
					continue
				}
				// Not where a run of it has the document still to do, or has it out.
				if _, err := tx.ExecContext(ctx, `INSERT INTO attribute_fills (attribute_id, document_id) SELECT ?1, ?2
					WHERE NOT EXISTS (SELECT 1 FROM reprocess_documents x JOIN reprocess_runs r ON r.id = x.run_id
						WHERE x.document_id = ?2 AND r.attribute_id = ?1 AND r.state <> 'ended'
						AND (x.state IN ('sent', 'answered') OR x.state = 'waiting' AND r.state = 'running'))
					ON CONFLICT DO UPDATE SET tries = 0, after = 0`, x.ID, d.id); err != nil {
					return err
				}
			}
		}
		if q := res.NoDate; q != nil && q.Doubt != nil && len(q.Doubt.Others) > 0 {
			if err := noteNoDate(ctx, tx, d.id, q, p.Now()); err != nil {
				return err
			}
		}
		if err := store.Reindex(ctx, tx, []int64{d.id}); err != nil {
			return err
		}
		status, step, reason := "processing", stepFiling, ""
		if res.NeedsLook {
			status = "needs_look"
			step, reason = waitsOn(res, noSender)
		}
		if badDate {
			status, step, reason = "needs_look", fixDate, reasonBadDate
		}
		// Unread pages outrank the rest: reading them again redoes the details too.
		if len(unread) > 0 {
			status, step, reason = "needs_look", fixRetry, store.UnreadReason(unread)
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
			if err := store.SettleDateOrder(ctx, tx, system.Principal(), d.id, p.Now()); err != nil {
				return err
			}
		}
		return p.next(ctx, tx, d.id, KindEmbed, nil)
	})
	if err == nil {
		p.Queue.Wake()
		if fillLater {
			p.WakeFill()
		}
	}
	return err
}

// emptyDetails takes away what the document holds for each of the details, none
// of which is an ID, where that is among unsure. It returns those now empty: a
// value that Archive was sure of stays.
func (a *applier) emptyDetails(set attributes.Set, keys, unsure []string) (empty []string, err error) {
	for _, key := range keys {
		x, ok := set.ByKey(key)
		if !ok {
			continue
		}
		f := filedDoc{current: map[string]any{}}
		err := a.tx.QueryRowContext(a.ctx, `SELECT note, sender_id, type_id FROM documents WHERE id = ?`, a.id).Scan(&f.note, &f.sender, &f.typ)
		if err != nil {
			return nil, err
		}
		if f.current[key], err = filedValue(a.ctx, a.tx, f, x, a.id); err != nil {
			return nil, err
		}
		if !isEmpty(f.current[key]) && !slices.Contains(unsure, key) {
			continue
		}
		if err := a.empty(f, x); err != nil {
			return nil, err
		}
		empty = append(empty, key)
	}
	return empty, nil
}

// openQuestions are the details that the document was still asked about when it
// was sent to be filed. It keeps its doubts once a person has answered them.
func openQuestions(ctx context.Context, tx *sql.Tx, id int64) (keys []string, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT q.value ->> 'field' FROM documents d, json_each(IIF(json_valid(d.doubts), d.doubts, '[]')) q
		WHERE d.id = ? AND NOT EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND h.undone_at IS NULL
			AND (h.user_id IS NOT NULL OR h.via_claude = 1) AND (h.field = 'confirmed'
				OR EXISTS (SELECT 1 FROM history s WHERE s.document_id = h.document_id AND s.field = 'settled' AND s.new = h.id)))`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// waitsOn is the step and the reason with which a document waits on res, a
// settled reading that needs a look. noSender says that it has no sender and
// could be asked for one.
func waitsOn(res classify.Result, noSender bool) (step, reason string) {
	step, reason = fixRetry, res.Reason
	if reason == "" && len(res.Doubts) > 0 {
		reason = StoredReason(res.Doubts[0].Why)
	}
	// One the model is sure of does without a sender it does not doubt, and so
	// does one without a date.
	if noSender && (res.Low && !res.Undated || slices.ContainsFunc(res.Doubts, func(q classify.Doubt) bool { return q.Field == "sender" })) {
		step = fixSender
	}
	return step, cmp.Or(reason, reasonUnsure)
}

// dateEdited reports whether the history holds a person's edit of the date.
func dateEdited(ctx context.Context, q db.Queryer, id int64) (edited bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field = 'date' AND undone_at IS NULL
		AND (user_id IS NOT NULL OR via_claude = 1))`, id).Scan(&edited)
	return edited, err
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

// collectionExists reports whether a collection chosen from the earlier rule
// set is still there.
func collectionExists(ctx context.Context, tx *sql.Tx, id int64) bool {
	var one int
	return tx.QueryRowContext(ctx, `SELECT 1 FROM collections WHERE id = ?`, id).Scan(&one) == nil
}

// applier writes the changes of one classification, or of a run over filed
// documents, and their history.
type applier struct {
	p   *Pipeline
	ctx context.Context
	tx  *sql.Tx
	id  int64
	now int64
	// batch is that of the run writing, so that it can be undone as a whole.
	batch string
	wrote bool
}

func (a *applier) log(field string, oldJ, newJ any) error {
	// A run writes over no hand mark, and records that it found none: undo takes
	// a mark it finds later as put since.
	var batch, wasSet any
	if a.batch != "" {
		batch, wasSet = a.batch, false
	}
	a.wrote = true
	_, err := a.tx.ExecContext(a.ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch, was_set)
		VALUES (?, ?, NULL, 0, ?, ?, ?, ?, ?)`, a.id, a.now, field, oldJ, newJ, batch, wasSet)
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

// setRef points a sender or type column at the named value, creating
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
	// The value's own name: the answer may be one it was merged or renamed from.
	kept, err := a.name(table, sql.NullInt64{Int64: id, Valid: true})
	if err != nil {
		return err
	}
	newJ, _ := json.Marshal(ref{ID: id, Name: kept})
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

func (a *applier) list(l store.ListField) ([]ref, error) {
	//nolint:gosec // names come from a fixed map, and the collation is a constant
	rows, err := a.tx.QueryContext(a.ctx, "SELECT v.id, v.name FROM "+l.Join+" j JOIN "+l.Table+" v ON v.id = j."+l.Column+
		" WHERE j.document_id = ? ORDER BY v.name COLLATE "+db.Natural+", v.id", a.id)
	return refs(rows, err)
}

// refs reads rows of id and name.
func refs(rows *sql.Rows, err error) ([]ref, error) {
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

// setList replaces the document's values of a list field with the named ones.
// Names the taxonomy refuses are skipped, and when it refuses all of them the
// document keeps what it has.
func (a *applier) setList(kind, field string, names []string) error {
	l := store.ListFields[field]
	old, err := a.list(l)
	if err != nil {
		return err
	}
	next := []ref{}
	for _, n := range names {
		id, err := taxonomy.Upsert(a.ctx, a.tx, kind, n)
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
	if len(next) == 0 {
		return nil
	}
	if len(next) == len(old) && !slices.ContainsFunc(next, func(r ref) bool {
		return !slices.ContainsFunc(old, func(o ref) bool { return o.ID == r.ID })
	}) {
		return nil
	}
	if _, err := a.tx.ExecContext(a.ctx, "DELETE FROM "+l.Join+" WHERE document_id = ?", a.id); err != nil { //nolint:gosec // names come from a fixed map
		return err
	}
	for _, v := range next {
		if _, err := a.tx.ExecContext(a.ctx, "INSERT INTO "+l.Join+" (document_id, "+l.Column+") VALUES (?, ?)", a.id, v.ID); err != nil { //nolint:gosec // names come from a fixed map
			return err
		}
	}
	if next, err = a.list(l); err != nil {
		return err
	}
	oldJ, _ := json.Marshal(old)
	newJ, _ := json.Marshal(next)
	return a.log(field, string(oldJ), string(newJ))
}
