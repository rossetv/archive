package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/taxonomy"
)

// listMost is how many values one call may merge or delete, few enough to be
// read in one question.
const listMost = 20

// listed is the values a merge or delete is about: one, or several.
func listed(one int64, several []int64) ([]int64, error) {
	if (one == 0) == (len(several) == 0) {
		return nil, badInput("give either one id or a list of ids")
	}
	if len(several) == 0 {
		return []int64{one}, nil
	}
	ids := slices.Compact(slices.Sorted(slices.Values(several)))
	if len(ids) > listMost {
		return nil, badInput(fmt.Sprintf("give at most %d values in a call", listMost))
	}
	return ids, nil
}

// removeValues merges the values into one, or deletes them where into is 0, once
// the person said yes. args is the call as it came.
func (t *tools) removeValues(ctx context.Context, action string, a attributes.Attribute, ids []int64, into int64, args any) (any, error) {
	kind := a.Key
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	if err := t.listsCapped(ctx, len(ids)); err != nil {
		return nil, err
	}
	named := ids
	if into != 0 {
		named = append(slices.Clone(ids), into)
	}
	if err := t.knownAccounts(ctx, a, named...); err != nil {
		return nil, err
	}
	// Read for all before any is changed, so that a call naming a wrong one changes nothing.
	var all []taxonomy.Preview
	for _, id := range ids {
		pv, err := t.Taxonomy.Preview(ctx, t.p, kind, id, into)
		if err != nil {
			return nil, err
		}
		all = append(all, pv)
	}
	if canAsk(ctx) {
		words, err := t.removalWords(ctx, action, a, ids, into, all)
		if err != nil {
			return nil, err
		}
		if res, err := t.consent(ctx, action+"_value", args, all, words); res != nil || err != nil {
			return res, err
		}
	}
	var out changedOut
	for i, id := range ids {
		batch, err := t.removeValue(ctx, action, kind, id, into, all[i])
		if err != nil {
			if i == 0 {
				return nil, err
			}
			out.Message = fmt.Sprintf("stopped after %d of %d: %s", i, len(ids), errorText(action+"_value", err))
			return out, nil
		}
		if out.Batch != "" && batch != "" {
			out.Batch += between
		}
		out.Batch += batch
	}
	out.OK = true
	return out, nil
}

func (t *tools) removeValue(ctx context.Context, action, kind string, id, into int64, pv taxonomy.Preview) (batch string, err error) {
	before, err := t.lastList(ctx)
	if err != nil {
		return "", err
	}
	detail := map[string]any{"name": pv.From}
	if into != 0 {
		detail["into"] = pv.Into
		err = t.Taxonomy.Merge(ctx, t.p, kind, id, into)
	} else {
		err = t.Taxonomy.Delete(ctx, t.p, kind, id)
	}
	if err != nil {
		return "", err
	}
	t.logValueChange(ctx, kind, action, id, detail)
	return t.madeSince(ctx, before), nil
}

func (t *tools) removalWords(ctx context.Context, action string, a attributes.Attribute, ids []int64, into int64, all []taxonomy.Preview) (string, error) {
	const undoable = " You can undo this in Activity."
	target := ""
	if all[0].Into != "" {
		called, err := t.called(ctx, a, into, all[0].Into)
		if err != nil {
			return "", err
		}
		target = " into " + called
	}
	var names []string
	for i, pv := range all {
		called, err := t.called(ctx, a, ids[i], pv.From)
		if err != nil {
			return "", err
		}
		names = append(names, called)
	}
	if len(all) == 1 {
		pv := all[0]
		words := "Claude wants to " + action + " " + thing(a, names[0]) + target + ": " + changing(pv.Documents)
		if target != "" {
			words += ", and " + shown(pv.From) + " leaves the list"
		}
		return words + "." + undoable, nil
	}
	for i, pv := range all {
		count := noneSeen
		if pv.Documents > 0 {
			count = counted(pv.Documents)
		}
		names[i] += " (" + count + ")"
	}
	_, many := plain(a)
	if many == "" {
		many = "values of " + shown(a.Name)
	}
	return fmt.Sprintf("Claude wants to %s %d %s%s: %s. They leave the list.", action, len(all), many, target, strings.Join(names, ", ")) + undoable, nil
}
