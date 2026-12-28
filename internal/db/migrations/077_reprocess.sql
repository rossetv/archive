-- Reprocessing of filed documents, and Origin as a ready-made attribute.

-- attributes is rebuilt as 070 made it, only to let builtin be 'origin'. The triggers
-- that read it go first, since the rebuild fails with them in place.
DROP TRIGGER senders_aliases;
DROP TRIGGER types_aliases;
DROP TRIGGER tags_aliases;
DROP TRIGGER people_aliases;

-- Its count, so that the id of a row never comes back.
CREATE TEMP TABLE attributes_count AS SELECT seq FROM sqlite_sequence WHERE name = 'attributes';

CREATE TABLE attributes_new (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    key         TEXT NOT NULL UNIQUE,
    builtin     TEXT UNIQUE CHECK (builtin IN ('sender', 'type', 'person', 'tag', 'note', 'account', 'amount', 'due', 'expires', 'about', 'number', 'origin')),
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('one', 'several', 'id', 'text', 'date', 'amount')),
    rule        TEXT NOT NULL DEFAULT '',
    line        TEXT NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    ask         INTEGER NOT NULL DEFAULT 0 CHECK (ask IN (0, 1)),
    everywhere  INTEGER NOT NULL DEFAULT 1 CHECK (everywhere IN (0, 1)),
    on_rows     INTEGER NOT NULL DEFAULT 0 CHECK (on_rows IN (0, 1)),
    position    INTEGER NOT NULL,
    made_at     INTEGER NOT NULL,
    deleted_at  INTEGER,
    merged_into INTEGER REFERENCES attributes(id),
    cleared_at  INTEGER
);
INSERT INTO attributes_new (id, key, builtin, name, kind, rule, line, enabled, ask, everywhere, on_rows, position, made_at, deleted_at, merged_into, cleared_at)
SELECT id, key, builtin, name, kind, rule, line, enabled, ask, everywhere, on_rows, position, made_at, deleted_at, merged_into, cleared_at FROM attributes;
DROP TABLE attributes;
ALTER TABLE attributes_new RENAME TO attributes;
CREATE UNIQUE INDEX attributes_on_rows ON attributes(on_rows) WHERE on_rows = 1;
UPDATE sqlite_sequence SET seq = max(seq, COALESCE((SELECT seq FROM attributes_count), 0)) WHERE name = 'attributes';
DROP TABLE attributes_count;

CREATE TRIGGER senders_aliases AFTER DELETE ON senders BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'sender');
END;
CREATE TRIGGER types_aliases AFTER DELETE ON types BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'type');
END;
CREATE TRIGGER tags_aliases AFTER DELETE ON tags BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'tag');
END;
CREATE TRIGGER people_aliases AFTER DELETE ON people BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'person');
END;

-- A household may have an attribute of its own by the name.
INSERT INTO attributes (key, builtin, name, kind, rule, line, enabled, ask, position, made_at)
SELECT 'origin', 'origin',
    IIF(EXISTS (SELECT 1 FROM attributes WHERE deleted_at IS NULL AND name = 'Origin' COLLATE NOCASE), 'Digital or scanned', 'Origin'),
    'one', 'Archive fills this in from the file itself.', 'Digital-born, or scanned from paper', 0, 0, max(position) + 1, 0
FROM attributes;
INSERT INTO attribute_values (attribute_id, name) SELECT id, 'Digital-born' FROM attributes WHERE builtin = 'origin';
INSERT INTO attribute_values (attribute_id, name) SELECT id, 'Scanned' FROM attributes WHERE builtin = 'origin';

-- Which value of Origin is which, whatever the household calls them.
CREATE TABLE origin_values (
    which    TEXT PRIMARY KEY CHECK (which IN ('digital', 'scanned')),
    value_id INTEGER NOT NULL,
    name     TEXT NOT NULL
) WITHOUT ROWID;
INSERT INTO origin_values
SELECT IIF(v.name = 'Scanned', 'scanned', 'digital'), v.id, v.name
FROM attribute_values v JOIN attributes a ON a.id = v.attribute_id AND a.builtin = 'origin';

-- One reprocessing of the filed documents.
CREATE TABLE reprocess_runs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    batch         TEXT NOT NULL, -- shared by the runs of one press, and on their history entries
    way           TEXT NOT NULL CHECK (way IN ('fill', 'redo', 'origin')),
    attribute_id  INTEGER REFERENCES attributes(id), -- NULL for instructions
    rules         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(rules)), -- the instructions, or the attribute's rule and name as they were
    name          TEXT NOT NULL,
    scope         TEXT NOT NULL CHECK (json_valid(scope)),
    provider      TEXT NOT NULL DEFAULT '',
    model         TEXT NOT NULL DEFAULT '',
    rate          TEXT NOT NULL CHECK (rate IN ('free', 'half', 'full')),
    state         TEXT NOT NULL CHECK (state IN ('running', 'stopped', 'ended')),
    why           TEXT NOT NULL DEFAULT '', -- '', 'person', 'rule_changed', 'rule_deleted', 'rule_off', 'no_half_price', 'over_estimate', 'model_gone', 'undone', 'replaced', 'old'
    resting       TEXT NOT NULL DEFAULT '', -- '', 'key', 'billing', 'down', 'other'
    user_id       INTEGER REFERENCES users(id) ON DELETE SET NULL,
    via_claude    INTEGER NOT NULL DEFAULT 0,
    started_at    INTEGER NOT NULL,
    ended_at      INTEGER,
    undone_at     INTEGER,
    estimate      INTEGER, -- millionths of a dollar, NULL for not known
    tokens        INTEGER NOT NULL DEFAULT 0, -- it would send
    first_estimate INTEGER, -- estimate and tokens as agreed at the start, which never change
    first_tokens   INTEGER NOT NULL DEFAULT 0,
    cost          INTEGER NOT NULL DEFAULT 0,
    priced        INTEGER NOT NULL DEFAULT 1,
    input_tokens  INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    billed        INTEGER NOT NULL DEFAULT 0 -- calls that used input tokens
);

CREATE TABLE reprocess_batches (
    id        INTEGER PRIMARY KEY,
    run_id    INTEGER NOT NULL REFERENCES reprocess_runs(id) ON DELETE CASCADE,
    token     TEXT NOT NULL UNIQUE,
    remote    TEXT NOT NULL DEFAULT '',
    files     TEXT NOT NULL DEFAULT '[]',
    documents INTEGER NOT NULL,
    state     TEXT NOT NULL CHECK (state IN ('sending', 'sent', 'cancelling', 'stored', 'ended')),
    sent_at   INTEGER NOT NULL,
    look_at   INTEGER NOT NULL
);

CREATE TABLE reprocess_documents (
    run_id      INTEGER NOT NULL REFERENCES reprocess_runs(id) ON DELETE CASCADE,
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    state       TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'sent', 'answered', 'done', 'unanswered', 'left')),
    tries       INTEGER NOT NULL DEFAULT 0,
    after       INTEGER NOT NULL DEFAULT 0,
    batch_id    INTEGER,
    bytes       INTEGER NOT NULL DEFAULT 0, -- of the request sent
    held        BLOB, -- hash of the values sent
    answer      TEXT, -- emptied once used
    PRIMARY KEY (run_id, document_id)
) WITHOUT ROWID;
CREATE INDEX reprocess_documents_state ON reprocess_documents(run_id, state);
CREATE INDEX reprocess_documents_document ON reprocess_documents(document_id);

-- What earlier calls really used; halved once calls passes 1000.
CREATE TABLE ai_use (
    provider      TEXT NOT NULL,
    model         TEXT NOT NULL,
    way           TEXT NOT NULL CHECK (way IN ('filing', 'fill', 'redo')),
    calls         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    input_tokens  INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    PRIMARY KEY (provider, model, way)
) WITHOUT ROWID;

-- Models the provider refused to take at half price; holds for 30 days.
CREATE TABLE no_half_price (
    provider TEXT NOT NULL,
    model    TEXT NOT NULL,
    at       INTEGER NOT NULL,
    PRIMARY KEY (provider, model)
) WITHOUT ROWID;

-- A fill no longer shows how far it is.
DROP TABLE attribute_filled;
