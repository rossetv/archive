package pipeline

// Going through filed documents again under a new or changed rule: which
// documents, what is asked, and the write that changes one. A value changes only
// while the document is out of the Trash, nobody set it by hand, no open
// question is about it and it is what was sent.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/money"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

var _ reprocess.Filer = (*Pipeline)(nil)

const (
	wayFill = "fill"
	wayRedo = "redo"
)

const (
	// sizeWithoutText is what a document's values weigh in a request that
	// sends no text.
	sizeWithoutText = 400
	// keptScopes bounds the answers about what instructions can change.
	keptScopes = 100
)

// Ready is the filing model, and whether a key for it works.
func (p *Pipeline) Ready(ctx context.Context) (ai.Provider, string, bool, error) {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return "", "", false, err
	}
	provider, model := ai.Provider(cfg.Classify.Provider), cfg.Classify.Model
	_, err = p.client(ctx, cfg.Classify)
	if errors.Is(err, ErrNoKey) {
		return provider, model, false, nil
	}
	if err != nil {
		return provider, model, false, err
	}
	part := health.AIOpenAI
	if provider == ai.Anthropic {
		part = health.AIAnthropic
	}
	if p.Health != nil && slices.ContainsFunc(p.Health.Snapshot(), func(s health.Status) bool {
		return s.Part == part && !s.OK && (s.Fault == health.FaultKey || s.Fault == health.FaultBilling)
	}) {
		return provider, model, false, nil
	}
	return provider, model, true, nil
}

// Scope asks what the instructions can change. The answer is kept by their words
// and the attributes that are on.
func (p *Pipeline) Scope(ctx context.Context, rules []string) (reprocess.Scope, error) {
	var none reprocess.Scope
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return none, err
	}
	c, err := p.client(ctx, cfg.Classify)
	if err != nil {
		return none, err
	}
	set, err := attributes.Load(ctx, p.DB.R)
	if err != nil {
		return none, err
	}
	ask := classify.ScopeAsk(rules, set)
	key := cfg.Classify.Provider + "\n" + cfg.Classify.Model + "\n" + ask.User
	p.mu.Lock()
	found, ok := p.scopes[key]
	p.mu.Unlock()
	if ok {
		return found, nil
	}
	var raw json.RawMessage
	// A person waits for this answer, so it takes no slot and waits out no pause.
	err = p.reportCalls(ctx, 0, cfg, cfg.Classify.Provider, c, func() (err error) {
		call, cancel := context.WithTimeout(ctx, p.fillWait)
		defer cancel()
		raw, _, err = c.Classify(call, cfg.Classify.Model, ask.System, ask.Rules, ask.User, ask.Schema)
		return err
	})
	if err != nil {
		return none, err
	}
	got, err := classify.ReadScope(set, raw)
	if err != nil {
		return none, err
	}
	found = reprocess.Scope{Details: got.Details, Text: got.Text}
	p.mu.Lock()
	if p.scopes == nil || len(p.scopes) >= keptScopes {
		p.scopes = map[string]reprocess.Scope{}
	}
	p.scopes[key] = found
	p.mu.Unlock()
	return found, nil
}

// chosen is what follows "FROM documents d" to choose what a run goes through:
// every filed document, and for an attribute only those where it applies and was
// not set by hand, and to fill it in only those that hold nothing.
func chosen(a attributes.Attribute, way string) (string, []any) {
	where := " WHERE d.trashed_at IS NULL AND d.status <> 'processing' AND NOT " + query.Held("d")
	if a.ID == 0 {
		return where, nil
	}
	id := strconv.FormatInt(a.ID, 10)
	where += " AND (? OR d.collection_id IN (SELECT collection_id FROM attribute_collections WHERE attribute_id = " + id + "))" +
		" AND d.set_by_person & ? = 0 AND NOT EXISTS (SELECT 1 FROM document_by_hand h WHERE h.document_id = d.id AND h.attribute_id = " + id + ")"
	if way != wayRedo {
		where += " AND NOT (" + heldSQL(a) + ")"
	}
	return where, []any{a.Everywhere, int64(fieldOf[a.Key])}
}

// Choose writes the documents of a run and returns how many there are.
func (p *Pipeline) Choose(ctx context.Context, tx *sql.Tx, run reprocess.Run) (int, error) {
	var a attributes.Attribute
	if run.AttributeID != 0 {
		set, err := attributes.Load(ctx, tx)
		if err != nil {
			return 0, err
		}
		var ok bool
		if a, ok = set.ByKey(run.Key); !ok {
			return 0, fmt.Errorf("pipeline: no attribute %q to choose documents for", run.Key)
		}
	}
	where, args := chosen(a, run.Way)
	res, err := tx.ExecContext(ctx, "INSERT INTO reprocess_documents (run_id, document_id) SELECT ?, d.id FROM documents d"+where, //nolint:gosec // conditions are fixed text and numbers
		append([]any{run.ID}, args...)...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil || run.AttributeID == 0 {
		return int(n), err
	}
	// The run takes over what Fill still had to do, or both would pay for it.
	_, err = tx.ExecContext(ctx, `DELETE FROM attribute_fills WHERE attribute_id = ?
		AND document_id IN (SELECT document_id FROM reprocess_documents WHERE run_id = ?)`, run.AttributeID, run.ID)
	return int(n), err
}

// Size is what a run of the subject would go through. Bytes counts the pages
// each request sends and one real request's static part for every document.
func (p *Pipeline) Size(ctx context.Context, pr authz.Principal, s reprocess.Subject, sc reprocess.Scope) (reprocess.Size, error) {
	var out reprocess.Size
	set, err := attributes.Load(ctx, p.DB.R)
	if err != nil {
		return out, err
	}
	var a attributes.Attribute
	switch {
	case len(s.Rules) > 0:
	case s.Draft != nil:
		a = attributes.Attribute{Key: "a0", Name: s.Draft.Name, Kind: attributes.Kind(s.Draft.Kind), Rule: s.Draft.Rule, Enabled: true, Everywhere: true}
	default:
		var ok bool
		if a, ok = set.ByKey(s.Key); !ok {
			return out, reprocess.ErrNotFound
		}
	}
	// A draft has no id: every filed document is one it could be given.
	where, args := chosen(a, s.Way)
	seen, seenArgs := authz.Visible(pr, "d", authz.Live)
	if err := p.DB.R.QueryRowContext(ctx, "SELECT count(*), count(*) FILTER (WHERE "+seen+") FROM documents d"+where, //nolint:gosec // conditions are fixed text and numbers
		append(slices.Clone(seenArgs), args...)...).Scan(&out.Documents, &out.Seen); err != nil {
		return out, err
	}
	if out.Documents == 0 || a.ID != 0 && a.ByArchive() {
		return out, nil
	}
	var first int64
	if err := p.DB.R.QueryRowContext(ctx, "SELECT d.id FROM documents d"+where+" ORDER BY d.id LIMIT 1", args...).Scan(&first); err != nil { //nolint:gosec // conditions are fixed text and numbers
		return out, err
	}
	d, ok, err := p.load(ctx, first)
	if err != nil || !ok {
		return out, err
	}
	only := ""
	if s.Way == wayFill {
		only = a.Key
	}
	in, _, err := p.classifyInput(ctx, d, only)
	if err != nil {
		return out, err
	}
	// The pages are counted below, over all the documents.
	in.Pages = nil
	if s.Draft != nil {
		in.Attributes = append(in.Attributes, a)
	}
	var ask ai.Ask
	if s.Way == wayFill {
		ask = classify.FillAsk(in)
	} else {
		check := s.Rules
		if len(check) == 0 {
			check = []string{a.Name + ": " + a.Rule}
		}
		ask = classify.RedoAsk(in, classify.Redo{Check: check, Details: sc.Details, Text: sc.Text})
	}
	if !sc.Text {
		out.Bytes = int64(out.Documents) * int64(ask.Bytes()-len(ask.User)+sizeWithoutText)
		return out, nil
	}
	var text int64
	err = p.DB.R.QueryRowContext(ctx, `SELECT COALESCE(sum(min(?, COALESCE((SELECT sum(length(CAST(g.text AS BLOB))) FROM pages g
		WHERE g.document_id = d.id), 0))), 0) FROM documents d`+where, //nolint:gosec // conditions are fixed text and numbers
		append([]any{classify.MaxTextChars}, args...)...).Scan(&text)
	out.Bytes = int64(out.Documents)*int64(ask.Bytes()) + text
	return out, err
}

// filedDoc is one document as a run finds it.
type filedDoc struct {
	found, trashed, processing bool
	title, note                string
	date                       sql.NullString
	sender, typ                sql.NullInt64
	collection                 int64
	set                        attributes.Set
	// current is what is filed for the details in scope, by key.
	current map[string]any
	// details are those in scope that may change now.
	details []string
	// open is set when a detail was left out only for a question about it.
	open bool
}

// held is a hash of the values in scope, hand marks aside: a value marked without
// being changed is left out at the write instead.
func (f filedDoc) held() []byte {
	sum := sha256.Sum256([]byte(jsonText(f.current)))
	return sum[:]
}

func (p *Pipeline) lookAt(ctx context.Context, q db.Queryer, run reprocess.Run, id int64) (f filedDoc, err error) {
	var bits int64
	var status, step, doubts string
	var col sql.NullInt64
	// A paper that waits is as good as not there: filing it later goes by the
	// rules then in force, and a run must not stay open until it is answered.
	err = q.QueryRowContext(ctx, `SELECT title, note, doc_date, sender_id, type_id, collection_id, set_by_person, status, step, doubts, trashed_at IS NOT NULL
		FROM documents WHERE id = ? AND NOT `+query.Held("documents"), id).Scan(&f.title, &f.note, &f.date, &f.sender, &f.typ, &col, &bits, &status, &step, &doubts, &f.trashed)
	if errors.Is(err, sql.ErrNoRows) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	f.found, f.processing, f.collection = true, status == "processing", col.Int64
	if f.set, err = attributes.Load(ctx, q); err != nil {
		return f, err
	}
	byHand, err := addedByHand(ctx, q, id)
	if err != nil {
		return f, err
	}
	open := map[string]bool{}
	if status == "needs_look" {
		open[step] = step == fixDate || step == fixSender
		if doubts != "" {
			var list []classify.Doubt
			if err := json.Unmarshal([]byte(doubts), &list); err != nil {
				return f, err
			}
			for _, d := range list {
				open[d.Field] = true
			}
		}
	}
	mask := classify.Field(bits)
	if mask&classify.FieldDate == 0 {
		edited, err := store.DateEdited(ctx, q, id)
		if err != nil {
			return f, err
		}
		if edited {
			mask |= classify.FieldDate
		}
	}
	f.current = map[string]any{}
	for _, key := range run.Scope.Details {
		applies := true
		var value any
		switch key {
		case "title":
			value = f.title
		case "date":
			value = f.date.String
		default:
			x, ok := f.set.ByKey(key)
			if !ok || !x.On() || x.ByArchive() {
				continue
			}
			if value, err = filedValue(ctx, q, f, x, id); err != nil {
				return f, err
			}
			applies = x.Applies(f.collection)
		}
		f.current[key] = value
		switch {
		case !applies || byHand[key] || mask&fieldOf[key] != 0:
		case run.Way == wayFill && !isEmpty(value):
		case open[key]:
			f.open = true
		default:
			f.details = append(f.details, key)
		}
	}
	return f, nil
}

// filedValue is what the document holds for the attribute, as the AI is shown it.
func filedValue(ctx context.Context, q db.Queryer, f filedDoc, x attributes.Attribute, id int64) (any, error) {
	var text sql.NullString
	var amount sql.NullInt64
	var currency string
	var err error
	switch {
	case x.Builtin == "note":
		return f.note, nil
	case x.Kind == attributes.ID:
		err = q.QueryRowContext(ctx, `SELECT printed FROM document_values WHERE document_id = ? AND attribute_id = ?`, id, x.ID).Scan(&text)
	case x.Kind == attributes.One || x.Kind == attributes.Several:
		src := x.Source()
		//nolint:gosec // the source is built from the attribute, and the collation is a constant
		rows, err := q.QueryContext(ctx, "SELECT v.id, v.name FROM "+src.Links+" j JOIN "+src.Values+
			" v ON v.id = j.value_id WHERE j.document_id = ? ORDER BY v.name COLLATE "+db.Natural+", v.id", id)
		list, err := refs(rows, err)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for _, r := range list {
			names = append(names, r.Name)
		}
		if x.Kind == attributes.Several {
			return names, nil
		}
		return strings.Join(names, ""), nil
	default:
		err = q.QueryRowContext(ctx, `SELECT text, amount, currency FROM document_details WHERE document_id = ? AND attribute_id = ?`,
			id, x.ID).Scan(&text, &amount, &currency)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if amount.Valid {
		return money.Format(amount.Int64, currency), err
	}
	return text.String, err
}

func isEmpty(v any) bool {
	if list, ok := v.([]string); ok {
		return len(list) == 0
	}
	return v == ""
}

// Ask is the request for one document of a run, and a hash of what it sends.
func (p *Pipeline) Ask(ctx context.Context, run reprocess.Run, doc int64) (ai.Ask, []byte, reprocess.Need, error) {
	var none ai.Ask
	if run.AttributeID != 0 && p.isFilling(run.AttributeID, doc) {
		return none, nil, reprocess.Later, nil
	}
	f, err := p.lookAt(ctx, p.DB.R, run, doc)
	switch {
	case err != nil:
		return none, nil, 0, err
	case !f.found || f.trashed:
		return none, nil, reprocess.Gone, nil
	case f.processing:
		return none, nil, reprocess.Later, nil
	case len(f.details) == 0:
		if run.AttributeID != 0 && !f.open {
			return none, nil, reprocess.Gone, nil
		}
		return none, nil, reprocess.Nothing, nil
	case !run.Scope.Text && run.Way == wayRedo && !slices.ContainsFunc(f.details, func(k string) bool { return !isEmpty(f.current[k]) }):
		return none, nil, reprocess.Nothing, nil
	}
	d, ok, err := p.load(ctx, doc)
	if err != nil || !ok {
		return none, nil, reprocess.Gone, err
	}
	in, err := p.runInput(ctx, run, d)
	if err != nil {
		return none, nil, 0, err
	}
	if run.Way == wayFill {
		if blank(in.Pages) {
			return none, nil, reprocess.Nothing, nil
		}
		return classify.FillAsk(in), f.held(), reprocess.Send, nil
	}
	r := redo(run, f)
	if r.Text && blank(in.Pages) {
		return none, nil, reprocess.Nothing, nil
	}
	return classify.RedoAsk(in, r), f.held(), reprocess.Send, nil
}

func (p *Pipeline) runInput(ctx context.Context, run reprocess.Run, d document) (classify.Input, error) {
	only := ""
	if run.Way == wayFill {
		only = run.Key
	}
	in, _, err := p.classifyInput(ctx, d, only)
	return in, err
}

func redo(run reprocess.Run, f filedDoc) classify.Redo {
	check := run.Rules
	if run.AttributeID != 0 && len(run.Rules) == 2 {
		check = []string{run.Rules[1] + ": " + run.Rules[0]}
	}
	return classify.Redo{Check: check, Details: f.details, Text: run.Scope.Text, Current: f.current}
}

// Use writes what the answer for a document changes, in one transaction with the
// run's record of it.
func (p *Pipeline) Use(ctx context.Context, run reprocess.Run, doc int64, held []byte, raw json.RawMessage, in reprocess.Hold) error {
	d, ok, err := p.load(ctx, doc)
	if err != nil {
		return err
	}
	var input classify.Input
	if ok {
		if input, err = p.runInput(ctx, run, d); err != nil {
			return err
		}
	}
	return p.hold(ctx, run, doc, in, func(tx *sql.Tx, a *applier) (reprocess.Outcome, error) {
		f, err := p.lookAt(ctx, tx, run, doc)
		switch {
		case err != nil:
			return 0, err
		case !f.found || f.trashed:
			return reprocess.Same, nil
		case f.processing || !slices.Equal(f.held(), held):
			return reprocess.Again, nil
		case len(f.details) == 0:
			return reprocess.Same, nil
		}
		if run.Way == wayFill {
			res, err := classify.ReadFill(input, raw)
			if err != nil {
				return reprocess.Unusable, nil
			}
			x, _ := f.set.ByKey(run.Key)
			if err := a.fill(x, f.set, res); err != nil {
				return 0, err
			}
			if !a.wrote {
				return reprocess.Empty, nil
			}
			return reprocess.Changed, nil
		}
		changes, err := classify.ReadRedo(input, redo(run, f), raw)
		if err != nil {
			return reprocess.Unusable, nil
		}
		for _, key := range f.details {
			c, named := changes[key]
			if !named {
				continue
			}
			if err := a.change(f, key, c); err != nil {
				return 0, err
			}
		}
		if !a.wrote {
			return reprocess.Same, nil
		}
		return reprocess.Changed, nil
	})
}

// hold runs write in the transaction that records its outcome, unless the run no
// longer runs.
func (p *Pipeline) hold(ctx context.Context, run reprocess.Run, doc int64, in reprocess.Hold,
	write func(tx *sql.Tx, a *applier) (reprocess.Outcome, error)) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		if ok, err := in.Go(tx); err != nil || !ok {
			return err
		}
		a := &applier{p: p, ctx: ctx, tx: tx, id: doc, now: p.Now().Unix(), batch: run.Batch}
		o, err := write(tx, a)
		if err != nil {
			return err
		}
		if a.wrote {
			if err := store.Reindex(ctx, tx, []int64{doc}); err != nil {
				return err
			}
		}
		return in.End(tx, o)
	})
}

// change writes the new value of one detail.
func (a *applier) change(f filedDoc, key string, c classify.Changed) error {
	switch key {
	case "title":
		if c.Title == f.title {
			return nil
		}
		return a.set("title", "title", c.Title, strJSON(f.title), strJSON(c.Title))
	case "date":
		if c.Date == f.date.String {
			return nil
		}
		var old any
		if f.date.Valid {
			old = strJSON(f.date.String)
		}
		return a.set("date", "doc_date", c.Date, old, strJSON(c.Date))
	}
	x, _ := f.set.ByKey(key)
	if c.Empty {
		return a.empty(f, x)
	}
	switch x.Builtin {
	case "sender":
		return a.setRef("sender", x.Key, "senders", "sender_id", f.sender, c.Value.Names[0])
	case "type":
		return a.setRef("type", x.Key, "types", "type_id", f.typ, c.Value.Names[0])
	case "person":
		return a.setList(taxonomy.Person, "person", c.Value.Names)
	case "tag":
		return a.setList(taxonomy.Tag, "tags", c.Value.Names)
	case "note":
		if c.Value.Text == f.note {
			return nil
		}
		return a.set("note", "note", c.Value.Text, strJSON(f.note), strJSON(c.Value.Text))
	}
	if x.Kind == attributes.ID {
		return a.fillAccount(x, f.set.On("sender"), classify.Result{Values: map[string]classify.Value{x.Key: c.Value}})
	}
	return a.setValue(x, c.Value)
}

// empty takes away what the document holds for the attribute, with a history
// entry whose new side undo reads as nothing.
func (a *applier) empty(f filedDoc, x attributes.Attribute) error {
	if isEmpty(f.current[x.Key]) {
		return nil
	}
	switch {
	case x.Builtin == "sender" || x.Builtin == "type":
		table, col, cur := "senders", "sender_id", f.sender
		if x.Builtin == "type" {
			table, col, cur = "types", "type_id", f.typ
		}
		name, err := a.name(table, cur)
		if err != nil {
			return err
		}
		return a.set(x.Key, col, nil, refJSON(cur, name), nil)
	case x.Builtin == "note":
		return a.set("note", "note", "", strJSON(f.note), strJSON(""))
	case x.Builtin == "person" || x.Builtin == "tag":
		l := store.ListFields[attributes.HistoryField(x.Key)]
		old, err := a.list(l)
		if err != nil {
			return err
		}
		if _, err := a.tx.ExecContext(a.ctx, "DELETE FROM "+l.Join+" WHERE document_id = ?", a.id); err != nil { //nolint:gosec // names come from a fixed map
			return err
		}
		return a.log(l.Field, jsonText(old), "[]")
	case x.Kind == attributes.ID:
		return a.setAccount(x, choice{})
	case x.Kind == attributes.One || x.Kind == attributes.Several:
		src := x.Source()
		//nolint:gosec // the source is built from the attribute's number
		rows, err := a.tx.QueryContext(a.ctx, "SELECT v.id, v.name FROM "+src.Links+" j JOIN "+src.Values+
			" v ON v.id = j.value_id WHERE j.document_id = ? ORDER BY v.name COLLATE "+db.Natural+", v.id", a.id)
		old, err := refs(rows, err)
		if err != nil {
			return err
		}
		if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM document_values WHERE document_id = ? AND attribute_id = ?`, a.id, x.ID); err != nil {
			return err
		}
		if x.Kind == attributes.Several {
			return a.log(x.Key, jsonText(old), "[]")
		}
		return a.log(x.Key, jsonText(old[0]), nil)
	}
	var old any
	if x.Kind == attributes.Amount {
		var m struct {
			Amount   int64  `json:"amount"`
			Currency string `json:"currency"`
		}
		if err := a.tx.QueryRowContext(a.ctx, `SELECT amount, currency FROM document_details WHERE document_id = ? AND attribute_id = ?`,
			a.id, x.ID).Scan(&m.Amount, &m.Currency); err != nil {
			return err
		}
		old = jsonText(m)
	} else {
		old = jsonText(f.current[x.Key])
	}
	if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM document_details WHERE document_id = ? AND attribute_id = ?`, a.id, x.ID); err != nil {
		return err
	}
	return a.log(x.Key, old, nil)
}

// Look gives one document of an origin run its Origin, from the file.
func (p *Pipeline) Look(ctx context.Context, run reprocess.Run, doc int64, in reprocess.Hold) error {
	d, ok, err := p.load(ctx, doc)
	if err != nil {
		return err
	}
	var digital, known bool
	if ok {
		if digital, known, err = p.digital(ctx, d); err != nil {
			return err
		}
	}
	return p.hold(ctx, run, doc, in, func(tx *sql.Tx, a *applier) (reprocess.Outcome, error) {
		var processing bool
		err := tx.QueryRowContext(ctx, `SELECT status = 'processing' FROM documents WHERE id = ? AND trashed_at IS NULL AND NOT `+query.Held("documents"), doc).Scan(&processing)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return reprocess.Same, nil
		case err != nil:
			return 0, err
		case processing:
			return reprocess.Again, nil
		case !known:
			return reprocess.Empty, nil
		}
		if err := a.setOrigin(digital); err != nil || !a.wrote {
			return reprocess.Same, err
		}
		return reprocess.Changed, nil
	})
}

// Client is the client of a provider.
func (p *Pipeline) Client(ctx context.Context, provider ai.Provider) (*ai.Client, error) {
	return p.Deps.Client(ctx, string(provider))
}

// Call is one full-price call for a document of a run, within the limiter; a
// provider that asks to be waited for is, however long ctx allows.
func (p *Pipeline) Call(ctx context.Context, run reprocess.Run, _ int64, c *ai.Client, ask ai.Ask) (json.RawMessage, ai.Usage, error) {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return nil, ai.Usage{}, err
	}
	var raw json.RawMessage
	var usage ai.Usage
	// All runs count as one document towards a provider refusing several.
	send := func() (err error) {
		call, cancel := context.WithTimeout(ctx, p.fillWait)
		defer cancel()
		raw, usage, err = c.Classify(call, run.Model, ask.System, ask.Rules, ask.User, ask.Schema)
		return err
	}
	err = p.reportCalls(ctx, 0, cfg, string(run.Provider), c, func() error {
		return p.request(ctx, string(run.Provider), 0, send)
	})
	// The wait alone returns ctx's own error, and nothing is in flight during it.
	if err != nil && err == ctx.Err() {
		err = errors.Join(err, &ai.Error{Kind: ai.Temporary, Unsent: true, Message: "stopped while waiting for the AI provider"})
	}
	p.used(ctx, run.Provider, run.Model, run.Way, ask.Bytes(), usage)
	return raw, usage, err
}

// used records what a call really sent and used, for the estimates. Failing to
// is no reason to lose the answer.
func (p *Pipeline) used(ctx context.Context, provider ai.Provider, model, way string, bytes int, u ai.Usage) {
	if u.InputTokens == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ai_use (provider, model, way, calls, bytes, input_tokens, output_tokens) VALUES (?, ?, ?, 1, ?, ?, ?)
			ON CONFLICT DO UPDATE SET calls = calls + 1, bytes = bytes + excluded.bytes,
			input_tokens = input_tokens + excluded.input_tokens, output_tokens = output_tokens + excluded.output_tokens`,
			provider, model, way, bytes, u.InputTokens, u.OutputTokens); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE ai_use SET calls = calls / 2, bytes = bytes / 2, input_tokens = input_tokens / 2,
			output_tokens = output_tokens / 2 WHERE provider = ? AND model = ? AND way = ? AND calls > 1000`, provider, model, way)
		return err
	})
	if err != nil {
		slog.Warn("could not record what a call used", "err", err)
	}
}
