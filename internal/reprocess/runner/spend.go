package runner

import (
	"context"
	"database/sql"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/reprocess"
)

// spend adds a call's usage to what the run has cost.
func spend(ctx context.Context, tx *sql.Tx, run reprocess.Run, u ai.Usage) error {
	var cost int64
	if price, ok := ai.Price(run.Provider, run.Model); ok {
		cost = price.Cost(u, run.Rate == "half")
	}
	_, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET cost = cost + ?, input_tokens = input_tokens + ?, output_tokens = output_tokens + ?,
		billed = billed + ? WHERE id = ?`, cost, u.InputTokens, u.OutputTokens, min(u.InputTokens, 1), run.ID)
	return err
}

// used records what batched calls really used, for the next estimate. A single
// call is recorded by the Filer that makes it.
func used(ctx context.Context, tx *sql.Tx, run reprocess.Run, calls, bytes int64, u ai.Usage) error {
	if calls == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ai_use (provider, model, way, calls, bytes, input_tokens, output_tokens) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (provider, model, way) DO UPDATE SET calls = calls + excluded.calls, bytes = bytes + excluded.bytes,
		input_tokens = input_tokens + excluded.input_tokens, output_tokens = output_tokens + excluded.output_tokens`,
		run.Provider, run.Model, run.Way, calls, bytes, u.InputTokens, u.OutputTokens); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE ai_use SET calls = calls / 2, bytes = bytes / 2, input_tokens = input_tokens / 2,
		output_tokens = output_tokens / 2 WHERE provider = ? AND model = ? AND way = ? AND calls > ?`,
		run.Provider, run.Model, run.Way, rememberAt)
	return err
}
