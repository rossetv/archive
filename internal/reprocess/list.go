package reprocess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
)

// What a run wrote into history, under its batch.
const written = `batch = ? AND user_id IS NULL AND via_claude = 0`

// List is the runs of the last 30 days, newest first, as p may see them.
func (s *Service) List(ctx context.Context, p authz.Principal) ([]api.Run, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	list, err := runs(ctx, s.DB.R, "WHERE r.state <> 'ended' OR r.ended_at >= ? ORDER BY r.id DESC", s.now().Add(-keptFor).Unix())
	if err != nil {
		return nil, err
	}
	out := []api.Run{}
	for _, r := range list {
		v, err := s.show(ctx, p, r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, p authz.Principal, id int64) (api.Run, error) {
	r, err := Get(ctx, s.DB.R, id)
	if err != nil {
		return api.Run{}, err
	}
	return s.show(ctx, p, r)
}

func stamp(t int64) string {
	if t == 0 {
		return ""
	}
	return time.Unix(t, 0).UTC().Format(time.RFC3339)
}

// sight is p as far as documents go: without the right to view, p is told of
// none. authz.Visible is scope alone and does not ask.
func sight(p authz.Principal) authz.Principal {
	if !p.Has(authz.View) {
		p.AllCollections, p.Collections, p.UserID = false, nil, 0
	}
	return p
}

// show is a run as p may see it: counts are of p's documents, costs are whole.
func (s *Service) show(ctx context.Context, p authz.Principal, r Run) (api.Run, error) {
	p = sight(p)
	out := api.Run{ID: r.ID, Way: r.Way, Key: r.Key, Name: r.Name, Rules: r.Rules, State: r.State, Why: r.Why,
		Resting: r.Resting, Rate: r.Rate, Within: within(r.Rate, r.Provider), Unseen: !p.AllCollections, Known: r.Priced,
		StartedAt: stamp(r.StartedAt), Undone: r.UndoneAt != 0, Together: []int64{}, Can: []string{}}
	if r.AttributeID != 0 {
		out.Rules = r.Rules[:1]
	}
	if r.State == stateEnded {
		out.EndedAt = stamp(r.EndedAt)
	}
	if r.Priced {
		out.Cost = spent(r.Cost)
	}

	vis, visArgs := authz.Visible(p, "d", authz.Live)
	from := "FROM reprocess_documents r JOIN documents d ON d.id = r.document_id WHERE r.run_id = ? AND " + vis
	args := append([]any{r.ID}, visArgs...)
	if err := s.DB.R.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE r.state IN ('done', 'left', 'unanswered')),
		count(*) FILTER (WHERE r.state = 'unanswered') `+from, args...). //nolint:gosec // fixed text and the scope
		Scan(&out.Documents, &out.Done, &out.Unanswered); err != nil {
		return out, err
	}
	var open, unanswered int
	if err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state IN ('waiting', 'sent', 'answered')),
		count(*) FILTER (WHERE state = 'unanswered') FROM reprocess_documents WHERE run_id = ?`, r.ID).Scan(&open, &unanswered); err != nil {
		return out, err
	}
	// With all that p sees done, the numbers would read as a run that is over.
	if !p.AllCollections && open > 0 && out.Done == out.Documents && out.Done > 0 {
		out.Done--
	}
	if r.Way == wayFill {
		empty, err := s.empty(ctx, r, from, args)
		if err != nil {
			return out, err
		}
		out.Empty = empty
	}
	var err error
	if out.Changed, err = s.RunCounts(ctx, p, r.Batch); err != nil {
		return out, err
	}

	together, err := runs(ctx, s.DB.R, "WHERE r.batch = ? ORDER BY r.id", r.Batch)
	if err != nil {
		return out, err
	}
	running, undone := false, false
	for _, o := range together {
		running = running || o.State == stateRunning
		undone = undone || o.UndoneAt != 0
		if o.ID != r.ID {
			out.Together = append(out.Together, o.ID)
		}
	}
	retry := r.State == stateEnded && r.Why == "" && unanswered > 0
	switch {
	case r.State == stateRunning:
		out.Can = append(out.Can, "stop")
	case r.State == stateStopped:
		out.Can = append(out.Can, "carry_on")
	case retry:
		out.Can = append(out.Can, "retry")
	}
	if r.State == stateStopped || retry {
		states := [2]string{"waiting", "sent"}
		if retry {
			states = [2]string{"unanswered", "unanswered"}
		}
		now, err := rest(ctx, s.DB.R, r, states[0], states[1])
		if err != nil {
			return out, err
		}
		out.Rest = figure(r, now)
	}
	var wrote bool
	if err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE `+written+`)`, r.Batch).Scan(&wrote); err != nil {
		return out, err
	}
	if wrote && !running && !undone {
		out.Can = append(out.Can, "undo")
	}
	return out, nil
}

// empty counts the documents of a fill that were gone through and hold nothing.
func (s *Service) empty(ctx context.Context, r Run, from string, args []any) (n int, err error) {
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return 0, err
	}
	a, ok := set.ByKey(r.Key)
	if !ok {
		return 0, nil
	}
	holds := fmt.Sprintf("SELECT document_id FROM document_details WHERE attribute_id = %d", a.ID)
	switch links := a.Source().Links; {
	case links != "":
		holds = "SELECT document_id FROM " + links
	case a.Builtin == "note":
		holds = "SELECT id FROM documents WHERE note <> ''"
	}
	err = s.DB.R.QueryRowContext(ctx, "SELECT count(*) "+from+" AND r.state = 'done' AND d.id NOT IN ("+holds+")", args...).Scan(&n) //nolint:gosec // fixed text and the scope
	return n, err
}

// Changes lists what the runs of one press changed, as p may see it.
func (s *Service) Changes(ctx context.Context, p authz.Principal, id, after int64, limit int) (api.ReprocessChanges, error) {
	if err := admin(p); err != nil {
		return api.ReprocessChanges{}, err
	}
	r, err := Get(ctx, s.DB.R, id)
	if err != nil {
		return api.ReprocessChanges{}, err
	}
	return s.RunChanges(ctx, p, r.Batch, after, limit)
}

// Undo takes back what the runs of one press changed, once, also on documents p
// does not see. Of those it says only that there may be some.
func (s *Service) Undo(ctx context.Context, p authz.Principal, id int64) (api.UndoRunResponse, error) {
	out := api.UndoRunResponse{Skipped: []api.SkippedDocument{}, Unseen: !sight(p).AllCollections}
	if err := admin(p); err != nil {
		return out, err
	}
	r, err := Get(ctx, s.DB.R, id)
	if err != nil {
		return out, err
	}
	together, err := runs(ctx, s.DB.R, "WHERE r.batch = ?", r.Batch)
	if err != nil {
		return out, err
	}
	for _, o := range together {
		switch {
		case o.State == stateRunning:
			return out, ErrRunning
		case o.UndoneAt != 0:
			return out, ErrUndone
		}
	}

	// The caller's count is of the documents they see, taken before the undo.
	reader := sight(p)
	vis, args := authz.Visible(reader, "d", authz.Live)
	mine, err := s.ids(ctx, "SELECT id FROM history WHERE "+written+` AND undone_at IS NULL
		AND document_id IN (SELECT d.id FROM documents d WHERE `+vis+")", append([]any{r.Batch}, args...)...)
	if err != nil {
		return out, err
	}

	all := p
	all.AllCollections, all.Perms = true, p.Perms|authz.Edit
	skipped, err := s.UndoRun(ctx, all, r.Batch)
	if err != nil {
		return out, err
	}

	list, err := json.Marshal(mine)
	if err != nil {
		return out, err
	}
	if err := s.DB.R.QueryRowContext(ctx, `SELECT count(DISTINCT document_id) FROM history
		WHERE id IN (SELECT value FROM json_each(?)) AND undone_at IS NOT NULL`, string(list)).Scan(&out.Count); err != nil {
		return out, err
	}
	trashed, trashedArgs := authz.Visible(reader, "d", authz.InTrash)
	seen, err := s.ids(ctx, "SELECT d.id FROM documents d WHERE "+vis+" OR "+trashed, append(args, trashedArgs...)...)
	if err != nil {
		return out, err
	}
	inTrash, err := s.ids(ctx, "SELECT d.id FROM documents d WHERE "+trashed, trashedArgs...)
	if err != nil {
		return out, err
	}
	seesTrash := p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash)
	for _, sk := range skipped {
		if !slices.Contains(seen, sk.ID) {
			continue
		}
		// Still counted, under no id.
		if !seesTrash && slices.Contains(inTrash, sk.ID) {
			sk.ID = 0
		}
		out.Skipped = append(out.Skipped, sk)
	}
	return out, nil
}

func (s *Service) ids(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := s.DB.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}
