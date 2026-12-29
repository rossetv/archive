package pipeline

// Which account a document is on. The household's IDs are looked for in the
// document's own text, here on the server, so that the model is only told of
// those the document prints.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
)

// Why a person is asked which account a document is on.
const (
	whyTwo     = "Two numbers are printed on it."
	whySeveral = "Several numbers are printed on it."
	whyNear    = "It is one character off one you have."
	whyFits    = "Its number fits more than one account."
	whyMisread = store.ReasonMisread // whyNear without telling of the known account
	whySort    = store.ReasonOtherSortCode
	whyDigits  = "Its check digits do not add up."
	whySender  = store.ReasonOtherSender
	whyCheck   = store.ReasonCheckAccount // whySender without telling of the known account
)

// StoredReason is the reason to keep on a document for a doubt's line. All who
// see the document read it, and not all of them may see the known account that
// some lines tell of.
func StoredReason(why string) string {
	switch why {
	case whyNear:
		return whyMisread
	case whySender, whyFits, whySort:
		return whyCheck
	}
	return why
}

type pageText struct{ text, source string }

// docText is every page of a document, not only those the model is shown.
type docText struct {
	pages []pageText
	all   string
}

func readText(ctx context.Context, q db.Queryer, doc int64) (out docText, err error) {
	rows, err := q.QueryContext(ctx, `SELECT text, source FROM pages WHERE document_id = ? ORDER BY page`, doc)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	var texts []string
	for rows.Next() {
		var p pageText
		if err := rows.Scan(&p.text, &p.source); err != nil {
			return out, err
		}
		out.pages, texts = append(out.pages, p), append(texts, p.text)
	}
	out.all = strings.Join(texts, "\n")
	return out, rows.Err()
}

// scanned reports whether a page the AI read from a picture prints id.
func (d docText) scanned(id string) bool {
	return slices.ContainsFunc(d.pages, func(p pageText) bool { return p.source == "ai" && idmatch.Printed(p.text, id) })
}

// idBook is every ID of one attribute.
type idBook struct {
	owner map[string]int64  // the account, by idmatch.Norm
	shown map[string]string // as the ID is written, by idmatch.Norm
	ids   []string
}

func readIDs(ctx context.Context, q db.Queryer, x attributes.Attribute) (idBook, error) {
	b := idBook{owner: map[string]int64{}, shown: map[string]string{}}
	rows, err := q.QueryContext(ctx, `SELECT norm, value_id, shown FROM attribute_ids WHERE attribute_id = ? ORDER BY value_id, norm`, x.ID)
	if err != nil {
		return b, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var norm, shown string
		var value int64
		if err := rows.Scan(&norm, &value, &shown); err != nil {
			return b, err
		}
		b.owner[norm], b.shown[norm] = value, shown
		b.ids = append(b.ids, shown)
	}
	return b, rows.Err()
}

// choice is an account a document may be on, with the ID it prints for it.
type choice struct {
	value int64 // 0 for a new account
	id    string
}

// printed lists the known accounts whose IDs the text prints, each once, with
// the first of its IDs there.
func (b idBook) printed(found []string) (out []choice) {
	for _, id := range found {
		value := b.owner[idmatch.Norm(id)]
		if !slices.ContainsFunc(out, func(c choice) bool { return c.value == value }) {
			out = append(out, choice{value, id})
		}
	}
	return out
}

// accountCase is what is known about one ID attribute of the document.
type accountCase struct {
	x     attributes.Attribute
	book  idBook
	known []choice // those the document prints
}

// accountCases reads, for each ID attribute of set that is on, which known
// accounts the document prints.
func accountCases(ctx context.Context, q db.Queryer, set attributes.Set, text docText) (out []accountCase, found map[string][]string, err error) {
	found = map[string][]string{}
	for _, x := range set {
		if !x.On() || x.Kind != attributes.ID {
			continue
		}
		book, err := readIDs(ctx, q, x)
		if err != nil {
			return nil, nil, err
		}
		// The end of an IBAN is no account that has another IBAN.
		banked := book.banked()
		ids := slices.DeleteFunc(idmatch.Find(text.all, book.ids), func(id string) bool {
			return !isIBAN(bare(id)) && banked[book.owner[idmatch.Norm(id)]] && !idmatch.PrintedApart(text.all, id)
		})
		if len(ids) > 0 {
			found[x.Key] = ids
		}
		out = append(out, accountCase{x: x, book: book, known: book.printed(ids)})
	}
	return out, found, nil
}

// elsewhere reports whether the first of ids is another writing of one known
// account that is none of those the document prints.
func (c accountCase) elsewhere(ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	if _, exact := c.book.owner[idmatch.Norm(ids[0])]; exact {
		return false
	}
	fit := c.book.fits(ids[0])
	return len(fit) == 1 && !slices.ContainsFunc(c.known, func(k choice) bool { return k.value == fit[0].value })
}

// account decides which account the document is on, from what it prints and
// what the model gave. With why set nothing is picked: offers is then what a
// person has to choose between, the likeliest first. doubted is the model's own
// doubt, nil where it had none or the document names one known account, and
// unsure says that it had one. owner is who the document belongs to.
func (a *applier) account(c accountCase, text docText, v classify.Value, doubted *classify.Doubt, unsure, senderOn bool, owner authz.Principal) (pick choice, why string, offers []choice, err error) {
	var main string
	if len(v.IDs) > 0 {
		main = v.IDs[0]
	}
	ids := oneEach(text.parted(v.IDs))
	// An ID that is not known is the one known account it is another writing of.
	of := func(id string) choice {
		value, known := c.book.owner[idmatch.Norm(id)]
		if !known {
			if fit := c.book.fits(id); len(fit) == 1 {
				value = fit[0].value
			}
		}
		return choice{value, id}
	}
	add := func(more ...choice) {
		for _, m := range more {
			if m.id != "" && !slices.ContainsFunc(offers, func(o choice) bool {
				return m.value != 0 && o.value == m.value || idmatch.Norm(o.id) == idmatch.Norm(m.id)
			}) {
				offers = append(offers, m)
			}
		}
	}

	// One that the paper prints in another writing counts beside those it prints.
	if _, exact := c.book.owner[idmatch.Norm(main)]; !exact && len(c.known) > 0 && idmatch.Printed(text.all, main) {
		if m := of(main); m.value != 0 && !slices.ContainsFunc(c.known, func(k choice) bool { return k.value == m.value }) {
			c.known = append(slices.Clip(c.known), m)
		}
	}

	given := v.IDs
	if len(c.known) == 1 && of(main).value != c.known[0].value {
		given = []string{c.known[0].id}
	}
	full, has, err := a.otherSortCode(c, text, given)
	if err != nil {
		return choice{}, "", nil, err
	}
	switch {
	case full != "" && of(full).value != 0:
		pick = choice{of(full).value, given[0]}
	case full != "":
		add(append(has, choice{0, full})...)
		if doubted != nil {
			for _, o := range doubted.Others {
				if idmatch.Norm(o.Value) != idmatch.Norm(given[0]) {
					add(of(o.Value))
				}
			}
		}
		if has[0].value == 0 {
			return choice{}, whyTwo, offers, nil
		}
		return choice{}, whySort, offers, nil
	case len(c.known) == 1:
		pick = c.known[0]
	case len(c.known) > 1:
		i := slices.IndexFunc(c.known, func(k choice) bool { return k.value == of(main).value })
		if main != "" && i >= 0 {
			pick = choice{c.known[i].value, main}
		} else {
			why = whyTwo
			if len(c.known) > 2 {
				why = whySeveral
			}
		}
	case main != "":
		pick = of(main)
		if pick.value != 0 {
			break
		}
		near, err := a.near(c, text, main, owner)
		if err != nil {
			return choice{}, "", nil, err
		}
		fit := c.book.fits(main)
		otherKnown := slices.ContainsFunc(v.IDs[1:], func(id string) bool { return of(id).value != 0 })
		switch {
		case len(fit) > 1:
			why = whyFits
			add(fit...)
		case near.value != 0 || near.id != "":
			why = whyMisread
			if near.value != 0 {
				why = whyNear
				add(near)
			}
			add(pick)
		case idmatch.BadIBAN(main):
			why = whyDigits
		case len(ids) > 1 && !otherKnown:
			why = whyTwo
			if len(ids) > 2 {
				why = whySeveral
			}
			for _, id := range ids {
				add(of(id))
			}
		}
	}

	// Sure of the one known account it prints, whatever the model doubted.
	if doubted != nil && len(c.known) != 1 && why == "" {
		why = cmp.Or(doubted.Why, reasonUnsure)
	}
	// The model giving this very account without a doubt is enough, whoever sent it.
	if why == "" && pick.value != 0 && senderOn && (unsure || of(main).value != pick.value && !sameAccount(main, pick.id)) {
		var strange bool
		err = a.tx.QueryRowContext(a.ctx, `SELECT COALESCE(SUM(o.sender_id = d.sender_id) = 0, 0)
			FROM documents d, document_values v JOIN documents o ON o.id = v.document_id
			WHERE d.id = ?1 AND d.sender_id IS NOT NULL AND v.attribute_id = ?2 AND v.value_id = ?3 AND o.id <> ?1 AND o.sender_id IS NOT NULL`,
			a.id, c.x.ID, pick.value).Scan(&strange)
		if err != nil {
			return choice{}, "", nil, err
		}
		if strange {
			why, offers = whySender, []choice{pick}
			// The model's own ID, printed too, is likelier than one quoted from another sender.
			if main != "" && of(main).value != pick.value && idmatch.Printed(text.all, main) {
				why, offers = whyTwo, []choice{of(main), pick}
			}
			for _, id := range v.IDs {
				add(of(id))
			}
			if why == whyTwo && len(offers) > 2 {
				why = whySeveral
			}
			return choice{}, why, offers, nil
		}
	}
	if why == "" {
		return pick, "", nil, nil
	}
	if pick.id != "" {
		add(pick)
	} else if len(c.known) > 1 && main != "" && of(main).value != 0 {
		add(of(main))
	}
	if len(c.known) > 1 {
		add(c.known...)
	}
	if main != "" && len(c.known) == 0 {
		add(of(main))
	}
	if doubted != nil && len(c.known) == 0 {
		for _, o := range doubted.Others {
			add(of(o.Value))
		}
	}
	return choice{}, why, offers, nil
}

// otherSortCode is the first of ids with its sort code, where that is not the
// one of the accounts the number alone would lead to, which are has. It is ""
// also where a person put another paper with that sort code on that account.
func (a *applier) otherSortCode(c accountCase, text docText, ids []string) (full string, has []choice, err error) {
	if len(ids) == 0 {
		return "", nil, nil
	}
	main := ids[0]
	if value, exact := c.book.owner[idmatch.Norm(main)]; exact {
		has = []choice{{value, main}}
	} else {
		has = c.book.fits(main)
	}
	var ibans []string
	if len(has) == 0 {
		for _, id := range ids[1:] {
			if endsIn(bare(id), bare(main)) {
				has, ibans = []choice{{0, id}}, []string{id}
			}
		}
	}
	for _, id := range c.book.ids {
		if slices.ContainsFunc(has, func(h choice) bool { return h.value == c.book.owner[idmatch.Norm(id)] }) {
			ibans = append(ibans, id)
		}
	}
	if full = text.withSortCode(main, ibans); full == "" || len(has) != 1 || has[0].value == 0 {
		return full, has, nil
	}
	var told bool
	err = a.tx.QueryRowContext(a.ctx, `SELECT EXISTS (SELECT 1 FROM document_values v
		JOIN document_by_hand h ON h.document_id = v.document_id AND h.attribute_id = v.attribute_id
		JOIN pages p ON p.document_id = v.document_id
		WHERE v.attribute_id = ? AND v.value_id = ? AND v.document_id <> ? AND instr(p.text, ?) > 0)`,
		c.x.ID, has[0].value, a.id, strings.TrimSuffix(full, " "+main)).Scan(&told)
	if err != nil || told {
		return "", nil, err
	}
	return full, has, nil
}

// near reports whether a new ID is one character off a known one, on a page
// read from a picture. The known account is returned only where whoever can see
// this document can see that ID too; else the choice has no value.
func (a *applier) near(c accountCase, text docText, id string, owner authz.Principal) (choice, error) {
	i := slices.IndexFunc(c.book.ids, func(known string) bool { return idmatch.Near(id, known) })
	if i < 0 || !text.scanned(id) {
		return choice{}, nil
	}
	vis, args := authz.Visible(owner, "d", authz.Live)
	for _, known := range c.book.ids[i:] {
		if !idmatch.Near(id, known) {
			continue
		}
		value := c.book.owner[idmatch.Norm(known)]
		//nolint:gosec // vis is a condition with placeholders
		rows, err := a.tx.QueryContext(a.ctx, `SELECT v.printed FROM document_values v JOIN documents d ON d.id = v.document_id
			WHERE v.attribute_id = ? AND v.value_id = ? AND d.id <> ? AND d.awaiting_rules = 0
			AND d.collection_id = (SELECT collection_id FROM documents WHERE id = ?) AND `+vis,
			append([]any{c.x.ID, value, a.id, a.id}, args...)...)
		if err != nil {
			return choice{}, err
		}
		shown := false
		for rows.Next() {
			var printed string
			if err := rows.Scan(&printed); err != nil {
				_ = rows.Close()
				return choice{}, err
			}
			shown = shown || idmatch.Norm(printed) == idmatch.Norm(known)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return choice{}, err
		}
		if shown {
			return choice{value, known}, nil
		}
	}
	return choice{id: id}, nil
}

// accountDoubt is the question a person is asked about the offers.
func accountDoubt(key, why string, offers []choice) classify.Doubt {
	d := classify.Doubt{Field: key, Why: why, Value: offers[0].id, Printed: offers[0].id}
	for _, o := range offers {
		d.Accounts = append(d.Accounts, classify.Account{Value: o.value, IDs: []string{o.id}})
	}
	return d
}

// accountState is the account the document has as history holds it, nil for
// none, with its id and the ID read on this document.
func (a *applier) accountState(x attributes.Attribute) (any, int64, string, error) {
	var value int64
	var printed string
	err := a.tx.QueryRowContext(a.ctx, `SELECT value_id, printed FROM document_values WHERE document_id = ? AND attribute_id = ?`,
		a.id, x.ID).Scan(&value, &printed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, "", nil
	}
	if err != nil {
		return nil, 0, "", err
	}
	entry, err := a.accountRef(x, value, printed)
	return entry, value, printed, err
}

// accountRef is named by the ID of this document, never another of the
// account's: that one may be printed only where the reader may not look. joined
// are the IDs the account learnt here, which undoing the entry takes off.
func (a *applier) accountRef(x attributes.Attribute, value int64, printed string, joined ...string) (any, error) {
	name := printed
	err := a.tx.QueryRowContext(a.ctx, `SELECT shown FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, x.ID, idmatch.Norm(printed)).Scan(&name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return jsonText(struct {
		ID      int64    `json:"id"`
		Name    string   `json:"name"`
		Printed string   `json:"printed,omitempty"`
		Joined  []string `json:"joined,omitempty"`
	}{value, name, printed, joined}), nil
}

// addID puts the ID on its account, unless an account has it already, and
// reports whether it did.
func (a *applier) addID(x attributes.Attribute, c choice) (bool, error) {
	res, err := a.tx.ExecContext(a.ctx, `INSERT OR IGNORE INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`,
		x.ID, idmatch.Norm(c.id), c.value, c.id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// setAccount puts the document on the chosen account, making it when new; the
// zero choice takes the document off any.
func (a *applier) setAccount(x attributes.Attribute, c choice) error {
	old, value, printed, err := a.accountState(x)
	if err != nil {
		return err
	}
	if c.id == "" && old == nil {
		return nil
	}
	known := c.value != 0
	if c.id != "" && !known {
		if c.value, err = attributes.Upsert(a.ctx, a.tx, x, c.id); err != nil {
			return err
		}
		if _, err := a.addID(x, c); err != nil {
			return err
		}
	}
	if old != nil && value == c.value && idmatch.Norm(printed) == idmatch.Norm(c.id) {
		return nil
	}
	// A known account learns the IBAN a paper gives it, so that no other IBAN
	// ending in the same number joins it.
	var joined []string
	if known && isIBAN(bare(c.id)) {
		added, err := a.addID(x, c)
		if err != nil {
			return err
		}
		if added {
			joined = []string{c.id}
		}
	}
	if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM document_values WHERE document_id = ? AND attribute_id = ?`, a.id, x.ID); err != nil {
		return err
	}
	var next any
	if c.id != "" {
		if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (?, ?, ?, 1, ?)`,
			a.id, x.ID, c.value, c.id); err != nil {
			return err
		}
		if next, err = a.accountRef(x, c.value, c.id, joined...); err != nil {
			return err
		}
	}
	return a.log(x.Key, old, next)
}
