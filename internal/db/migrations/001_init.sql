-- Times are unix seconds. Booleans are 0/1 integers.

CREATE TABLE users (
    id              INTEGER PRIMARY KEY,
    email           TEXT NOT NULL UNIQUE COLLATE NOCASE,
    name            TEXT NOT NULL DEFAULT '',
    password_hash   TEXT,
    totp_secret_enc BLOB,
    totp_last_step  INTEGER NOT NULL DEFAULT 0,
    failed_logins   INTEGER NOT NULL DEFAULT 0 CHECK (failed_logins >= 0),
    locked_until    INTEGER,
    disabled        INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
    created_at      INTEGER NOT NULL
);

CREATE TABLE groups (
    id              INTEGER PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    perms           INTEGER NOT NULL DEFAULT 0 CHECK (perms >= 0),
    all_collections INTEGER NOT NULL DEFAULT 0 CHECK (all_collections IN (0, 1))
);

CREATE TABLE group_members (
    group_id INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
) WITHOUT ROWID;
CREATE INDEX group_members_user ON group_members(user_id);

CREATE TABLE collections (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1))
);
-- At most one default collection.
CREATE UNIQUE INDEX collections_one_default ON collections(is_default) WHERE is_default = 1;

CREATE TABLE group_collections (
    group_id      INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, collection_id)
) WITHOUT ROWID;
CREATE INDEX group_collections_collection ON group_collections(collection_id);

CREATE TABLE collection_rules (
    id            INTEGER PRIMARY KEY,
    position      INTEGER NOT NULL,
    kind          TEXT NOT NULL CHECK (kind IN ('received_at', 'brought_by', 'ai')),
    value         TEXT NOT NULL DEFAULT '',
    collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE
);
CREATE INDEX collection_rules_position ON collection_rules(position);

CREATE TABLE sessions (
    id          INTEGER PRIMARY KEY,
    token_hash  BLOB NOT NULL UNIQUE,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL DEFAULT 'normal' CHECK (kind IN ('normal', 'recovery')),
    created_at  INTEGER NOT NULL,
    last_seen   INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL,
    fresh_until INTEGER,
    ip          TEXT NOT NULL DEFAULT '',
    user_agent  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expires ON sessions(expires_at);

CREATE TABLE links (
    id         INTEGER PRIMARY KEY,
    token_hash BLOB NOT NULL UNIQUE,
    kind       TEXT NOT NULL CHECK (kind IN ('setup', 'invite', 'recovery', 'passkey')),
    user_id    INTEGER REFERENCES users(id) ON DELETE CASCADE,
    payload    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload)),
    expires_at INTEGER NOT NULL,
    used_at    INTEGER
);
CREATE INDEX links_expires ON links(expires_at);

CREATE TABLE passkeys (
    id            INTEGER PRIMARY KEY,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential_id BLOB NOT NULL UNIQUE,
    public_key    BLOB NOT NULL,
    sign_count    INTEGER NOT NULL DEFAULT 0,
    name          TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    last_used     INTEGER
);
CREATE INDEX passkeys_user ON passkeys(user_id);

CREATE TABLE stepup_grants (
    id         INTEGER PRIMARY KEY,
    token_hash BLOB NOT NULL UNIQUE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    nonce_hash BLOB NOT NULL,
    action     TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at    INTEGER
);
CREATE INDEX stepup_grants_expires ON stepup_grants(expires_at);

CREATE TABLE senders (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
CREATE TABLE types   (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
CREATE TABLE tags    (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
CREATE TABLE people  (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE);

CREATE TABLE documents (
    id                  INTEGER PRIMARY KEY,
    collection_id       INTEGER NOT NULL REFERENCES collections(id) ON DELETE RESTRICT,
    owner_id            INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    title               TEXT NOT NULL DEFAULT '',
    doc_date            TEXT CHECK (doc_date IS NULL OR doc_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
    sender_id           INTEGER REFERENCES senders(id) ON DELETE SET NULL,
    type_id             INTEGER REFERENCES types(id) ON DELETE SET NULL,
    person_id           INTEGER REFERENCES people(id) ON DELETE SET NULL,
    note                TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'processing' CHECK (status IN ('processing', 'ready', 'needs_look')),
    step                TEXT NOT NULL DEFAULT '',
    reason              TEXT NOT NULL DEFAULT '',
    filename            TEXT NOT NULL DEFAULT '',
    mime                TEXT NOT NULL DEFAULT '',
    sha256              TEXT NOT NULL CHECK (length(sha256) = 64),
    size                INTEGER NOT NULL DEFAULT 0 CHECK (size >= 0),
    pages               INTEGER NOT NULL DEFAULT 0 CHECK (pages >= 0),
    source              TEXT NOT NULL CHECK (source IN ('upload', 'email', 'claude')),
    source_detail       TEXT NOT NULL DEFAULT '',
    received_at_address TEXT NOT NULL DEFAULT '',
    ingest_key          TEXT UNIQUE,
    set_by_person       INTEGER NOT NULL DEFAULT 0 CHECK (set_by_person >= 0),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    trashed_at          INTEGER,
    trashed_by          INTEGER REFERENCES users(id) ON DELETE SET NULL,
    trashed_via_claude  INTEGER NOT NULL DEFAULT 0 CHECK (trashed_via_claude IN (0, 1))
);
CREATE INDEX documents_scope    ON documents(trashed_at, collection_id, doc_date);
CREATE INDEX documents_owner    ON documents(owner_id, trashed_at);
CREATE INDEX documents_sha256   ON documents(sha256);
CREATE INDEX documents_status   ON documents(status);
CREATE INDEX documents_created  ON documents(created_at);
CREATE INDEX documents_sender   ON documents(sender_id);
CREATE INDEX documents_type     ON documents(type_id);
CREATE INDEX documents_person   ON documents(person_id);
CREATE INDEX documents_trashed_by ON documents(trashed_by);

-- A migration that rebuilds documents must recreate this trigger.
CREATE TRIGGER documents_fts_delete AFTER DELETE ON documents BEGIN
    DELETE FROM fts WHERE rowid BETWEEN old.id * 100000 AND old.id * 100000 + 99999;
END;

CREATE TABLE document_tags (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    tag_id      INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (document_id, tag_id)
) WITHOUT ROWID;
CREATE INDEX document_tags_tag ON document_tags(tag_id);

CREATE TABLE pages (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    page        INTEGER NOT NULL CHECK (page >= 1),
    text        TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL CHECK (source IN ('layer', 'ai')),
    PRIMARY KEY (document_id, page)
) WITHOUT ROWID;

-- rowid = document_id*100000 + page. Page 0 holds title, sender, tags and
-- notes; pages 1 and up hold the text. This relies on limits.MaxPages < 100000.
CREATE VIRTUAL TABLE fts USING fts5(
    title, sender, tags, notes, text,
    tokenize = 'unicode61 remove_diacritics 2',
    prefix = '2 3'
);

CREATE TABLE embeddings (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    chunk       INTEGER NOT NULL,
    page        INTEGER NOT NULL,
    model       TEXT NOT NULL,
    scale       REAL NOT NULL,
    vec         BLOB NOT NULL,
    PRIMARY KEY (document_id, chunk)
) WITHOUT ROWID;

CREATE TABLE history (
    id          INTEGER PRIMARY KEY,
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    at          INTEGER NOT NULL,
    user_id     INTEGER REFERENCES users(id) ON DELETE SET NULL,
    via_claude  INTEGER NOT NULL DEFAULT 0 CHECK (via_claude IN (0, 1)),
    field       TEXT NOT NULL,
    old         TEXT CHECK (old IS NULL OR json_valid(old)),
    new         TEXT CHECK (new IS NULL OR json_valid(new)),
    batch       TEXT,
    undone_at   INTEGER
);
CREATE INDEX history_document ON history(document_id, at);
CREATE INDEX history_user     ON history(user_id);
CREATE INDEX history_batch    ON history(batch) WHERE batch IS NOT NULL;

CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY,
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    payload     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload)),
    state       TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'done', 'failed')),
    attempts    INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    run_after   INTEGER NOT NULL DEFAULT 0,
    last_error  TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE UNIQUE INDEX jobs_active ON jobs(document_id, kind) WHERE state IN ('queued', 'running');
CREATE INDEX jobs_pick ON jobs(state, run_after);

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL CHECK (json_valid(value))
) WITHOUT ROWID;

CREATE TABLE secrets (
    name       TEXT PRIMARY KEY,
    ciphertext BLOB NOT NULL,
    host       TEXT NOT NULL,
    set_at     INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE classification_rules (
    id       INTEGER PRIMARY KEY,
    position INTEGER NOT NULL,
    text     TEXT NOT NULL,
    enabled  INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1))
);
CREATE INDEX classification_rules_position ON classification_rules(position);

CREATE TABLE builtin_rules (
    id      TEXT PRIMARY KEY,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1))
) WITHOUT ROWID;

CREATE TABLE mail_seen (
    uidvalidity INTEGER NOT NULL,
    uid         INTEGER NOT NULL,
    message_id  TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL CHECK (state IN ('pending', 'done')),
    outcome     TEXT NOT NULL DEFAULT '',
    at          INTEGER NOT NULL,
    PRIMARY KEY (uidvalidity, uid)
) WITHOUT ROWID;

CREATE TABLE mail_senders (
    address TEXT PRIMARY KEY COLLATE NOCASE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX mail_senders_user ON mail_senders(user_id);

CREATE TABLE held_mail (
    id          INTEGER PRIMARY KEY,
    from_addr   TEXT NOT NULL,
    subject     TEXT NOT NULL DEFAULT '',
    received_at INTEGER NOT NULL,
    blob_sha256 TEXT NOT NULL CHECK (length(blob_sha256) = 64),
    size        INTEGER NOT NULL CHECK (size >= 0),
    attachments TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(attachments)),
    expires_at  INTEGER NOT NULL
);
CREATE INDEX held_mail_expires ON held_mail(expires_at);

CREATE TABLE upload_links (
    id         INTEGER PRIMARY KEY,
    token_hash BLOB NOT NULL UNIQUE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL,
    used_at    INTEGER,
    created_at INTEGER NOT NULL
);
CREATE INDEX upload_links_expires ON upload_links(expires_at);

CREATE TABLE oauth_clients (
    id            INTEGER PRIMARY KEY,
    client_id     TEXT NOT NULL UNIQUE,
    name          TEXT NOT NULL DEFAULT '',
    redirect_uris TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(redirect_uris)),
    created_at    INTEGER NOT NULL
);

CREATE TABLE oauth_codes (
    code_hash    BLOB PRIMARY KEY,
    client_id    TEXT NOT NULL REFERENCES oauth_clients(client_id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    challenge    TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    resource     TEXT NOT NULL DEFAULT '',
    expires_at   INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX oauth_codes_expires ON oauth_codes(expires_at);

CREATE TABLE oauth_tokens (
    id         INTEGER PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('access', 'refresh')),
    token_hash BLOB NOT NULL UNIQUE,
    family_id  TEXT NOT NULL,
    client_id  TEXT NOT NULL REFERENCES oauth_clients(client_id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    resource   TEXT NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL,
    revoked_at INTEGER,
    last_used  INTEGER
);
CREATE INDEX oauth_tokens_family ON oauth_tokens(family_id);
CREATE INDEX oauth_tokens_client ON oauth_tokens(client_id);
CREATE INDEX oauth_tokens_user   ON oauth_tokens(user_id);

CREATE TABLE security_log (
    id      INTEGER PRIMARY KEY,
    at      INTEGER NOT NULL,
    user_id INTEGER,
    kind    TEXT NOT NULL,
    detail  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail)),
    ip      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX security_log_at ON security_log(at);
