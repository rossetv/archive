-- Set on a document the AI stopped (no key, key refused, no credit, request
-- refused), so saving the AI settings can start those again.
ALTER TABLE documents ADD COLUMN ai_blocked INTEGER NOT NULL DEFAULT 0;
UPDATE documents SET ai_blocked = 1 WHERE status = 'needs_look'
    AND reason IN ('Set a model and its key in Settings', 'The AI key was refused; check it in Settings');
