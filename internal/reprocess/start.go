package reprocess

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

// Start begins one run for each subject, all under one batch, if agreed still
// covers what they would take. It is the only way a run comes to be.
func (s *Service) Start(ctx context.Context, p authz.Principal, subjects []Subject, agreed string) ([]api.Run, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	for _, sub := range subjects {
		if sub.Draft != nil {
			return nil, ErrNotStored
		}
	}
	pl, err := s.plan(ctx, p, subjects)
	if err != nil {
		return nil, err
	}
	switch {
	case pl.noKey:
		return nil, ErrNoKey
	case pl.out.Nothing:
		return nil, ErrNothing
	}
	seen, ok := parseAgreement(agreed)
	if !ok || !seen.covers(pl.agreed) {
		return nil, &EstimateChanged{pl.out}
	}

	batch := rand.Text()
	var ids []int64
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		ids = nil
		open, err := runs(ctx, tx, "WHERE r.state <> 'ended'")
		if err != nil {
			return err
		}
		var tokens, cost int64
		for _, pt := range pl.parts {
			tokens, cost = tokens+pt.tokens, cost+pt.cost
		}
		for _, pt := range pl.parts {
			if pt.nothing {
				continue
			}
			run, err := stored(ctx, tx, pt)
			if err != nil {
				return err
			}
			for _, o := range open {
				switch {
				case !sameRule(run, o):
				case o.State == stateRunning:
					return ErrAlreadyRunning
				default:
					if err := s.End(ctx, tx, o.ID, "replaced"); err != nil {
						return err
					}
				}
			}
			run.Batch, run.Rate = batch, pt.rate
			if run.Rate != free {
				run.Provider, run.Model = pl.agreed.Provider, pl.agreed.Model
			}
			// What the person saw is held to, shared out as the fresh figures are.
			run.Priced = seen.Cost != nil || run.Rate == free
			var estimate any
			if run.Priced {
				var all int64
				if seen.Cost != nil {
					all = *seen.Cost
				}
				estimate = share(all, pt.cost, cost)
			}
			rules, err := json.Marshal(run.Rules)
			if err != nil {
				return err
			}
			scope, err := json.Marshal(run.Scope)
			if err != nil {
				return err
			}
			r, err := tx.ExecContext(ctx, `INSERT INTO reprocess_runs
				(batch, way, attribute_id, rules, name, scope, provider, model, rate, state, user_id, via_claude, started_at, estimate, tokens, priced, first_estimate, first_tokens)
				VALUES (?, ?, NULLIF(?, 0), ?, ?, ?, ?, ?, ?, 'running', NULLIF(?, 0), ?, ?, ?, ?, ?, ?, ?)`,
				run.Batch, run.Way, run.AttributeID, string(rules), run.Name, string(scope), run.Provider, run.Model, run.Rate,
				p.UserID, p.ViaClaude, s.now().Unix(), estimate, share(seen.Tokens, pt.tokens, tokens), run.Priced,
				estimate, share(seen.Tokens, pt.tokens, tokens))
			if err != nil {
				return err
			}
			id, err := r.LastInsertId()
			if err != nil {
				return err
			}
			if run, err = Get(ctx, tx, id); err != nil {
				return err
			}
			if _, err := s.Filer.Choose(ctx, tx, run); err != nil {
				return err
			}
			open, ids = append(open, run), append(ids, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.wake()
	out := []api.Run{}
	for _, id := range ids {
		run, err := s.view(ctx, p, id)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

func share(all, part, of int64) int64 {
	if of == 0 {
		return 0
	}
	return int64(math.Round(float64(all) * float64(part) / float64(of)))
}

// stored is the run of a subject, taken from the rule as it is stored now.
func stored(ctx context.Context, tx *sql.Tx, pt part) (Run, error) {
	run := Run{Way: pt.way, Scope: pt.scope}
	if texts := pt.subject.Rules; len(texts) > 0 {
		list, err := instructions(ctx, tx)
		if err != nil {
			return run, err
		}
		for _, t := range texts {
			if !slices.Contains(list, t) {
				return run, ErrNotStored
			}
		}
		run.Rules, run.Name = texts, texts[0]
		if len(texts) > 1 {
			run.Name = fmt.Sprintf("%d instructions", len(texts))
		}
		return run, nil
	}
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return run, err
	}
	a, ok := set.ByKey(pt.subject.Key)
	if !ok || !a.On() {
		return run, ErrNotStored
	}
	run.AttributeID, run.Key, run.Name, run.Rules = a.ID, a.Key, a.Name, []string{a.Rule, a.Name}
	return run, nil
}

func instructions(ctx context.Context, q db.Queryer) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT text FROM classification_rules`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}
