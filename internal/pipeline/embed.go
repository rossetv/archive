package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/settings"
)

// reembedBatch is how many documents Reembed queues per transaction.
const reembedBatch = 200

// embedModel returns the model that makes meaning-search vectors, or "" when
// none is set (meaning search is then off and documents skip embedding).
func embedModel(cfg settings.AI) string {
	if cfg.Embed.Provider != string(ai.OpenAI) {
		return ""
	}
	if cfg.Embed.Model == "" {
		return ai.DefaultEmbedModel
	}
	return cfg.Embed.Model
}

// embed stores the document's embeddings and, last of all, marks a document
// that was still processing as ready.
func (p *Pipeline) embed(ctx context.Context, job jobs.Job) error {
	id := job.DocumentID
	// Nothing is paid for a paper that waits: it is filed, and embedded, later.
	if d, ok, err := p.load(ctx, id); err != nil || !ok || d.held {
		return err
	}
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	model := embedModel(cfg)
	if model == "" {
		return p.finish(ctx, id, nil, nil, nil, "")
	}
	c, err := p.client(ctx, settings.AIChoice{Provider: cfg.Embed.Provider, Model: model})
	if err != nil {
		return p.aiFailure(ctx, id, KindEmbed, err)
	}
	if err := p.setStep(ctx, id, stepFiling); err != nil {
		return err
	}
	// Title and sender are embedded with each chunk, so that a document is found
	// by what it is called and who sent it too.
	var title, sender string
	if err := p.DB.R.QueryRowContext(ctx, `SELECT d.title, COALESCE(s.name, '') FROM documents d
		LEFT JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, id).Scan(&title, &sender); err != nil {
		return err
	}
	var head string
	for _, s := range []string{title, sender} {
		if s != "" {
			head += s + "\n"
		}
	}
	// A batch of texts at a time, the chunks first and then the passages, of
	// which only the vectors are kept.
	var chunks []search.Chunk
	var vecs [][]float32
	var texts []string
	send := func() error {
		if len(texts) == 0 {
			return nil
		}
		err := p.reportCalls(ctx, id, cfg, cfg.Embed.Provider, c, func() error {
			return p.request(ctx, cfg.Embed.Provider, id, func() error {
				got, _, err := c.Embed(ctx, model, texts)
				vecs = append(vecs, got...)
				return err
			})
		})
		texts = texts[:0]
		return err
	}
	for ch, err := range search.Chunks(eachPage(ctx, p.DB.R, "pages", id)) {
		if err != nil {
			return err
		}
		texts = append(texts, head+ch.Text)
		ch.Text = ""
		chunks = append(chunks, ch)
		if len(texts) == ai.EmbedBatch {
			if err := send(); err != nil {
				return p.aiFailure(ctx, id, KindEmbed, err)
			}
		}
	}
	passages, err := search.Passages(eachPage(ctx, p.DB.R, "pages", id))
	if err != nil {
		return err
	}
	for _, ps := range passages {
		texts = append(texts, ps.Text)
		if len(texts) == ai.EmbedBatch {
			if err := send(); err != nil {
				return p.aiFailure(ctx, id, KindEmbed, err)
			}
		}
	}
	if err := send(); err != nil {
		return p.aiFailure(ctx, id, KindEmbed, err)
	}
	if err := p.finish(ctx, id, chunks, passages, vecs, model); err != nil {
		return err
	}
	// The model may have changed during the call, and a queued re-embed of
	// this document was refused while this job ran.
	if now, err := p.Settings.AI(ctx); err == nil && embedModel(now) != model {
		return fmt.Errorf("embedding model changed while embedding")
	}
	return nil
}

// finish stores the vectors (when there are any to store) and marks a
// processing document, or one waiting out a provider outage, ready. One still
// waiting for the rules asks for a collection instead.
// vecs holds the chunks' vectors and then the passages'.
func (p *Pipeline) finish(ctx context.Context, id int64, chunks []search.Chunk, passages []search.Passage, vecs [][]float32, model string) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		if model != "" {
			n := min(len(chunks), len(vecs))
			if err := search.StoreEmbeddings(ctx, tx, id, model, chunks, vecs[:n]); err != nil {
				return err
			}
			if err := search.StorePassages(ctx, tx, id, model, passages, vecs[n:]); err != nil {
				return err
			}
		}
		//nolint:gosec // conditions are fixed text
		_, err := tx.ExecContext(ctx, `UPDATE documents SET status = iif(awaiting_rules, 'needs_look', 'ready'),
				step = iif(awaiting_rules, 'collection', ''), reason = iif(awaiting_rules, 'Choose a collection', ''), ai_blocked = 0, updated_at = ?
			WHERE id = ? AND NOT `+query.Held("documents")+` AND (status = 'processing' OR (status = 'needs_look' AND reason = ?))`,
			p.Now().Unix(), id, reasonProviderDown)
		return err
	})
}

// Reembed queues an embed job for every document that has text but no vectors
// from the current embedding model and of the current kind, a batch at a time. It is safe to
// call again at any time: a document already queued is not queued twice, and
// one that is done or in the middle of a rerun chain is not picked. The jobs
// wait behind all others, so that a new document does not wait for them.
func (p *Pipeline) Reembed(ctx context.Context) error {
	return p.reembed(ctx, "")
}

// reembedFinished embeds the finished documents provider left without vectors,
// if it is the one that embeds. Those the AI stopped are restarted or left alone.
func (p *Pipeline) reembedFinished(ctx context.Context, provider ai.Provider) error {
	return p.reembed(ctx, provider)
}

// reembed queues the documents with text and no vectors from the current model;
// when only names a provider, just the finished ones it did not stop.
func (p *Pipeline) reembed(ctx context.Context, only ai.Provider) error {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	model := embedModel(cfg)
	if model == "" || only != "" && cfg.Embed.Provider != string(only) {
		return nil
	}
	after := int64(0)
	for {
		ids, err := p.pending(ctx, model, only != "", after, reembedBatch)
		if err != nil || len(ids) == 0 {
			return err
		}
		err = p.DB.Write(ctx, func(tx *sql.Tx) error {
			for _, id := range ids {
				// A rerun chain owns the document; its own embed comes last.
				var busy bool
				if err := tx.QueryRowContext(ctx, `SELECT d.status = 'processing' OR EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued','running'))
					FROM documents d WHERE d.id = ?`, id).Scan(&busy); err != nil {
					return err
				}
				if busy {
					continue
				}
				if err := p.next(ctx, tx, id, KindEmbed, jobs.Behind); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		p.Queue.Wake()
		after = ids[len(ids)-1]
	}
}

const withText = `EXISTS (SELECT 1 FROM pages g WHERE g.document_id = d.id AND trim(g.text, char(9, 10, 13, 32)) <> '')`
const withVectors = `EXISTS (SELECT 1 FROM embeddings e WHERE e.document_id = d.id AND e.model = ? AND e.prep = ?)`

func (p *Pipeline) pending(ctx context.Context, model string, finished bool, after int64, n int) ([]int64, error) {
	//nolint:gosec // conditions are fixed text
	rows, err := p.DB.R.QueryContext(ctx, `SELECT d.id FROM documents d WHERE d.id > ? AND `+withText+` AND NOT `+withVectors+`
		AND NOT `+query.Held("d")+` AND (NOT ? OR d.status = 'ready' AND d.ai_blocked = 0) ORDER BY d.id LIMIT ?`, after, model, search.Prep, finished, n)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, errors.Join(rows.Err(), rows.Close())
}

// ReindexStatus reports the background rebuild of the meaning-search index:
// whether embed jobs are waiting, and the share of documents with text that
// already have vectors from the current model and of the current kind.
func (p *Pipeline) ReindexStatus(ctx context.Context) (api.Reindex, error) {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return api.Reindex{}, err
	}
	model := embedModel(cfg)
	if model == "" {
		return api.Reindex{}, nil
	}
	var total, done, queued int
	err = p.DB.R.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(`+withVectors+`), 0) FROM documents d WHERE d.trashed_at IS NULL AND NOT `+query.Held("d")+` AND `+withText, model, search.Prep).Scan(&total, &done)
	if err != nil {
		return api.Reindex{}, err
	}
	err = p.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs j JOIN documents d ON d.id = j.document_id
		WHERE j.kind = ? AND j.state IN ('queued', 'running') AND d.trashed_at IS NULL AND NOT `+query.Held("d"), KindEmbed).Scan(&queued)
	if err != nil {
		return api.Reindex{}, err
	}
	out := api.Reindex{Running: queued > 0 && done < total, Percent: 100}
	if total > 0 {
		out.Percent = done * 100 / total
	}
	return out, nil
}
