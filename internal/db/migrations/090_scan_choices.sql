-- Archive may choose between two scans itself. 0: it will not choose for this pair; 1: it has yet to decide; 2: the
-- same, for a pair that was open before this and needs one fresh look first. Whoever undid an answer is asked.
ALTER TABLE copy_pairs ADD COLUMN untried INTEGER NOT NULL DEFAULT 1 CHECK (untried IN (0, 1, 2));
UPDATE copy_pairs SET untried = CASE
    WHEN state = 'finding' THEN 1
    WHEN state = 'open' AND NOT EXISTS (SELECT 1 FROM history h WHERE h.field = 'copy' AND h.undone_at IS NOT NULL
        AND h.new ->> '$.pair' = copy_pairs.id) THEN 2
    ELSE 0 END;

-- The files of scans that were not kept, so that adding one again leads to the one that was. No foreign keys:
-- a row has to outlive the dropped paper, which the Trash deletes.
CREATE TABLE dropped_scans (
    dropped_id INTEGER NOT NULL,
    kept_id    INTEGER NOT NULL,
    sha256     TEXT NOT NULL,
    stamp_sha  TEXT,
    PRIMARY KEY (dropped_id, sha256)
);
CREATE INDEX dropped_scans_sha ON dropped_scans(sha256);
CREATE INDEX dropped_scans_stamp ON dropped_scans(stamp_sha);

-- A deleted paper's id can be given to another, so no row may go on naming it. Where it was itself dropped for a
-- third, the rows that kept it lead to that one. Its own rows get an id below every other, which no paper has.
CREATE TRIGGER dropped_scans_kept_gone AFTER DELETE ON documents BEGIN
    UPDATE dropped_scans SET kept_id = (SELECT kept_id FROM dropped_scans WHERE dropped_id = OLD.id LIMIT 1)
        WHERE kept_id = OLD.id AND EXISTS (SELECT 1 FROM dropped_scans WHERE dropped_id = OLD.id);
    DELETE FROM dropped_scans WHERE kept_id = OLD.id;
    UPDATE dropped_scans SET dropped_id = (SELECT min(0, min(dropped_id)) - 1 FROM dropped_scans)
        WHERE dropped_id = OLD.id;
END;

-- A stamp that ends in the colon says that the file gives none.
INSERT OR IGNORE INTO dropped_scans (dropped_id, kept_id, sha256, stamp_sha)
    SELECT d.id, IIF(cp.answer = 'new', cp.new_id, cp.old_id), d.sha256, IIF(d.stamp_sha LIKE '%:', NULL, d.stamp_sha)
    FROM copy_pairs cp JOIN documents d ON d.id = IIF(cp.answer = 'new', cp.old_id, cp.new_id)
    WHERE cp.state = 'answered' AND cp.answer IN ('new', 'old');
INSERT OR IGNORE INTO dropped_scans (dropped_id, kept_id, sha256)
    SELECT s.dropped_id, s.kept_id, u.locked_sha FROM dropped_scans s JOIN unlocked_papers u ON u.document_id = s.dropped_id;

CREATE INDEX history_copy_by_archive ON history(at) WHERE field = 'copy' AND user_id IS NULL;
