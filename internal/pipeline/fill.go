package pipeline

// Filling one attribute on documents already filed. What is still to be done is
// in attribute_fills, so a restart carries on, and what is done in
// attribute_filled while any is left. It has no rows in jobs: arrivals
// go first, and a failure here never sends a document to Review.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
)

const (
	// fillLook is how long the fill rests with nothing it can do, unless woken.
	fillLook = 5 * time.Minute
	// fillBusy is how long it waits for the jobs that are due.
	fillBusy  = 2 * time.Second
	fillTries = 3
	// fillFailures is how much a document may fail before it is left: a call that
	// was never answered counts one, any other failure a third of the whole.
	fillFailures = 12
	// fillCallWait is how long a call of the fill is waited for. It must not
	// outlast the client's wait for an answer's start, so that this one ends first.
	fillCallWait = 5 * time.Minute
	// A provider that is down is waited for: the pause doubles between these.
	fillPauseFirst = time.Minute
	fillPauseMax   = 15 * time.Minute
)

// WakeFill tells Fill there is something to do. It never blocks.
func (p *Pipeline) WakeFill() {
	select {
	case p.wakeFill <- struct{}{}:
	default:
	}
}

// Fill fills in the attributes asked for on older documents, one document at a
// time, until ctx ends. It looks when it starts, when woken and every five
// minutes.
func (p *Pipeline) Fill(ctx context.Context) {
	for ctx.Err() == nil {
		wait, err := p.fillOne(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("could not fill in an attribute", "err", err)
		}
		if wait == 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-p.wakeFill:
		case <-time.After(wait):
		}
	}
}

// FillResting reports whether the fill's last try found no AI provider to use.
func (p *Pipeline) FillResting() bool { return p.fillResting.Load() }

// filling is one row of attribute_fills.
type filling struct {
	attribute attributes.Attribute
	document  int64
	tries     int
}

// fillOne does the next document that can be done, and says how long to wait
// before looking again: 0 to go on at once.
func (p *Pipeline) fillOne(ctx context.Context) (time.Duration, error) {
	f, wait, err := p.nextFill(ctx)
	if err != nil || wait > 0 {
		return max(wait, fillBusy), err
	}
	return p.fillDocument(ctx, f)
}

// fillDocument does one document's fill. The fill runs outside the job runner,
// so a panic is turned into a failed try here, or it would end the program and
// meet the same document after the restart.
func (p *Pipeline) fillDocument(ctx context.Context, f filling) (wait time.Duration, err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("fill panicked", "document", f.document, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			wait, err = p.fillFailed(ctx, f, fmt.Errorf("fill panicked: %v", v))
		}
	}()
	d, ok, err := p.load(ctx, f.document)
	if err != nil {
		return fillLook, err
	}
	collection, wanted, err := wants(ctx, p.DB.R, f.attribute, f.document)
	if err != nil {
		return fillLook, err
	}
	if !ok || !wanted || !f.attribute.Applies(collection) {
		return p.filled(ctx, f)
	}
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return fillLook, err
	}
	c, err := p.client(ctx, cfg.Classify)
	if errors.Is(err, ErrNoKey) {
		p.fillResting.Store(true)
		return fillLook, nil
	}
	if err != nil {
		return fillLook, err
	}
	in, _, err := p.classifyInput(ctx, d, f.attribute.Key)
	if err != nil {
		return fillLook, err
	}
	if blank(in.Pages) || !in.Attributes.On(f.attribute.Key) {
		return p.filled(ctx, f)
	}
	var res classify.Result
	// All fills count as one document towards a provider refusing several.
	err = p.withLimit(ctx, 0, cfg, cfg.Classify.Provider, c, func() (err error) {
		call, cancel := context.WithTimeout(ctx, p.fillWait)
		defer cancel()
		res, err = classify.Classify(call, c, cfg.Classify.Model, in)
		var e *ai.Error
		// Only a status the provider did send is worded differently for who asked.
		if errors.As(err, &e) && e.Kind == ai.Temporary && !e.Unsent && e.ToAsker() == e.Message {
			return fmt.Errorf("%w: %w", errNoAnswer, err)
		}
		return err
	})
	if !providerDown(err) {
		p.fillPause = 0
	}
	p.fillResting.Store(providerDown(err) || providerRefuses(err))
	if err == nil {
		p.used(ctx, ai.Provider(cfg.Classify.Provider), cfg.Classify.Model, wayFill, classify.FillAsk(in).Bytes(), res.Usage)
	}
	// A write that fails counts as a try too, or the document would be paid for
	// again at once, for ever.
	if err == nil {
		err = p.applyFill(ctx, d, f, res)
	}
	if err != nil {
		return p.fillFailed(ctx, f, err)
	}
	return 0, nil
}

// nextFill picks the next row to work on, or says how long until there may be one.
func (p *Pipeline) nextFill(ctx context.Context) (f filling, wait time.Duration, err error) {
	set, err := attributes.Load(ctx, p.DB.R)
	if err != nil {
		return f, fillLook, err
	}
	// Turning an attribute off or deleting it ends its fill.
	for _, a := range set {
		if a.On() {
			continue
		}
		var left bool
		if err := p.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM attribute_fills WHERE attribute_id = ?1)
			OR EXISTS (SELECT 1 FROM attribute_filled WHERE attribute_id = ?1)`, a.ID).Scan(&left); err != nil {
			return f, fillLook, err
		}
		if !left {
			continue
		}
		if err := p.DB.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_fills WHERE attribute_id = ?`, a.ID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM attribute_filled WHERE attribute_id = ?`, a.ID)
			return err
		}); err != nil {
			return f, fillLook, err
		}
	}
	now := p.Now().Unix()
	var due bool
	if err := p.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE state = 'running' OR state = 'queued' AND run_after <= ?)`,
		now).Scan(&due); err != nil || due {
		return f, fillBusy, err
	}
	var attribute int64
	// Those put off longest ago come after those never tried, so that no one
	// document holds up the rest.
	err = p.DB.R.QueryRowContext(ctx, `SELECT f.attribute_id, f.document_id, f.tries FROM attribute_fills f JOIN documents d ON d.id = f.document_id
		WHERE f.after <= ? AND d.trashed_at IS NULL AND d.status <> 'processing' ORDER BY f.after, f.attribute_id, f.document_id LIMIT 1`,
		now).Scan(&attribute, &f.document, &f.tries)
	if errors.Is(err, sql.ErrNoRows) {
		var at sql.NullInt64
		if err := p.DB.R.QueryRowContext(ctx, `SELECT MIN(after) FROM attribute_fills WHERE after > ?`, now).Scan(&at); err != nil || !at.Valid {
			return f, fillLook, err
		}
		return f, min(time.Duration(at.Int64-now)*time.Second, fillLook), nil
	}
	if err != nil {
		return f, fillLook, err
	}
	for _, a := range set {
		if a.ID == attribute {
			f.attribute = a
		}
	}
	return f, 0, nil
}

// wants reports whether the attribute is empty on the document and nobody set
// it by hand, and gives the document's collection.
func wants(ctx context.Context, q db.Queryer, a attributes.Attribute, doc int64) (collection int64, yes bool, err error) {
	var col sql.NullInt64
	var bits int64
	var held, hand bool
	err = q.QueryRowContext(ctx, `SELECT d.collection_id, d.set_by_person, `+heldSQL(a)+`,
		EXISTS (SELECT 1 FROM document_by_hand h WHERE h.document_id = d.id AND h.attribute_id = ?1)
		FROM documents d WHERE d.id = ?2`, a.ID, doc).Scan(&col, &bits, &held, &hand) //nolint:gosec // fixed texts and numbers
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return col.Int64, err == nil && !held && !hand && classify.Field(bits)&fieldOf[a.Key] == 0, err
}

// heldSQL is true of a document d that holds something for the attribute.
func heldSQL(a attributes.Attribute) string {
	switch a.Builtin {
	case "sender":
		return "d.sender_id IS NOT NULL"
	case "type":
		return "d.type_id IS NOT NULL"
	case "person":
		return "EXISTS (SELECT 1 FROM document_people x WHERE x.document_id = d.id)"
	case "tag":
		return "EXISTS (SELECT 1 FROM document_tags x WHERE x.document_id = d.id)"
	case "note":
		return "d.note <> ''"
	}
	id := strconv.FormatInt(a.ID, 10)
	return "EXISTS (SELECT 1 FROM document_values x WHERE x.document_id = d.id AND x.attribute_id = " + id + ")" +
		" OR EXISTS (SELECT 1 FROM document_details x WHERE x.document_id = d.id AND x.attribute_id = " + id + ")"
}

// filled takes a row off the list, and says how long to wait, as fillOne does.
func (p *Pipeline) filled(ctx context.Context, f filling) (time.Duration, error) {
	if err := p.DB.Write(ctx, func(tx *sql.Tx) error { return dropFill(ctx, tx, f) }); err != nil {
		return fillLook, err
	}
	return 0, nil
}

func dropFill(ctx context.Context, tx *sql.Tx, f filling) error {
	for _, q := range []string{
		`INSERT OR IGNORE INTO attribute_filled (attribute_id, document_id) SELECT ?1, id FROM documents WHERE id = ?2`,
		`DELETE FROM attribute_fills WHERE attribute_id = ?1 AND document_id = ?2`,
		// The count of what is done goes with the last one a fill can still do.
		`DELETE FROM attribute_filled WHERE attribute_id = ?1 AND NOT EXISTS (SELECT 1 FROM attribute_fills x
			JOIN documents d ON d.id = x.document_id WHERE x.attribute_id = ?1 AND d.trashed_at IS NULL)`,
	} {
		if _, err := tx.ExecContext(ctx, q, f.attribute.ID, f.document); err != nil {
			return err
		}
	}
	return nil
}

// providerRefuses reports a key, an account or a model the provider does not take.
func providerRefuses(err error) bool {
	var e *ai.Error
	return errors.As(err, &e) && (e.Kind == ai.Auth || e.Kind == ai.Billing || e.NoModel)
}

// errNoAnswer marks a call that was sent and got no answer. It may be billed
// all the same, so unlike other outages it cannot be repeated for ever.
var errNoAnswer = errors.New("sent, and not answered")

// providerDown reports a failure of the provider or the network that may pass.
// ai.KindOf will not do: it counts a failure of our own as temporary too.
func providerDown(err error) bool {
	var e *ai.Error
	return errors.As(err, &e) && e.Kind == ai.Temporary
}

// fillFailed counts a failed call against fillFailures. A document refused with
// a 400 is left at once; one that the provider being down, the key, the account
// or the model stopped waits and counts none.
func (p *Pipeline) fillFailed(ctx context.Context, f filling, failure error) (time.Duration, error) {
	switch {
	case ctx.Err() != nil:
		return fillLook, nil
	case errors.Is(failure, errStale):
		return fillBusy, nil
	case providerRefuses(failure):
		return fillLook, nil
	case providerDown(failure):
		p.fillPause = min(max(2*p.fillPause, fillPauseFirst), fillPauseMax)
		var err error
		switch {
		case !errors.Is(failure, errNoAnswer):
			err = p.putOffFill(ctx, f, p.fillPause, 0)
		case f.tries+1 >= fillFailures:
			_, err = p.filled(ctx, f)
		default:
			err = p.putOffFill(ctx, f, time.Minute<<(f.tries+1), 1)
		}
		return p.fillPause, errors.Join(failure, err)
	}
	const weight = fillFailures / fillTries
	if badRequest(failure) || f.tries+weight >= fillFailures {
		wait, err := p.filled(ctx, f)
		return wait, errors.Join(failure, err)
	}
	backoff := time.Duration(f.tries+1) * time.Minute
	err := p.putOffFill(ctx, f, backoff, weight)
	// A write or a reading of our own may fail for the next document too.
	var wait time.Duration
	if ai.KindOf(failure) == ai.Temporary && !errors.Is(failure, classify.ErrBadAnswer) {
		wait = backoff
	}
	return min(wait, fillLook), errors.Join(failure, err)
}

func (p *Pipeline) putOffFill(ctx context.Context, f filling, pause time.Duration, tries int) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE attribute_fills SET tries = tries + ?, after = ? WHERE attribute_id = ? AND document_id = ?`,
			tries, p.Now().Add(pause).Unix(), f.attribute.ID, f.document)
		return err
	})
}

// applyFill writes the one attribute, where it is still empty and wanted, and
// nothing else of the document. An answer the model was unsure of is left out.
func (p *Pipeline) applyFill(ctx context.Context, d document, f filling, res classify.Result) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		set, err := attributes.Load(ctx, tx)
		if err != nil {
			return err
		}
		x, ok := set.ByKey(f.attribute.Key)
		if !ok || !x.On() {
			return dropFill(ctx, tx, f)
		}
		collection, wanted, err := wants(ctx, tx, x, d.id)
		if err != nil {
			return err
		}
		if !wanted || !x.Applies(collection) {
			return dropFill(ctx, tx, f)
		}
		a := &applier{p: p, ctx: ctx, tx: tx, id: d.id, now: p.Now().Unix()}
		if err := a.fill(x, set, res); err != nil {
			return err
		}
		if err := store.Reindex(ctx, tx, []int64{d.id}); err != nil {
			return err
		}
		return dropFill(ctx, tx, f)
	})
}

// fill writes the answer for the one attribute, which the document does not hold.
func (a *applier) fill(x attributes.Attribute, set attributes.Set, res classify.Result) error {
	switch x.Builtin {
	case "sender":
		if res.Sender != "" {
			return a.setRef("sender", x.Key, "senders", "sender_id", sql.NullInt64{}, res.Sender)
		}
	case "type":
		if res.Type != "" {
			return a.setRef("type", x.Key, "types", "type_id", sql.NullInt64{}, res.Type)
		}
	case "person":
		return a.setList(x.Key, "person", res.People)
	case "tag":
		return a.setList(x.Key, "tags", res.Tags)
	case "note":
		if res.Note != "" {
			return a.set("note", "note", res.Note, strJSON(""), strJSON(res.Note))
		}
	default:
		if x.Kind == attributes.ID {
			return a.fillAccount(x, set.On("sender"), res)
		}
		if v, ok := res.Values[x.Key]; ok {
			return a.setValue(x, v)
		}
	}
	return nil
}

// fillAccount is the account of a fill, which asks nothing: where a person
// would be asked, it stays empty.
func (a *applier) fillAccount(x attributes.Attribute, senderOn bool, res classify.Result) error {
	text, err := readText(a.ctx, a.tx, a.id)
	if err != nil {
		return err
	}
	cases, _, err := accountCases(a.ctx, a.tx, attributes.Set{x}, text)
	if err != nil || len(cases) == 0 {
		return err
	}
	// Who may see a near account matters only to a question, which is not put.
	pick, why, _, err := a.account(cases[0], text, res.Values[x.Key], nil, senderOn, authz.Principal{})
	if err != nil || why != "" || pick.id == "" {
		return err
	}
	return a.setAccount(x, pick)
}
