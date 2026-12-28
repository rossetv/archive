-- UIDs mean something only within one mailbox. Rows from before carry '' until the first poll claims them for the mailbox it reads.
CREATE TABLE mail_seen_new (
    mailbox         TEXT NOT NULL DEFAULT '',
    uidvalidity     INTEGER NOT NULL,
    uid             INTEGER NOT NULL,
    message_id      TEXT NOT NULL DEFAULT '',
    state           TEXT NOT NULL CHECK (state IN ('pending', 'done')),
    outcome         TEXT NOT NULL DEFAULT '',
    at              INTEGER NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    first_failed_at INTEGER NOT NULL DEFAULT 0,
    last_attempt_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (mailbox, uidvalidity, uid)
) WITHOUT ROWID;
INSERT INTO mail_seen_new (uidvalidity, uid, message_id, state, outcome, at, attempts, first_failed_at, last_attempt_at)
    SELECT uidvalidity, uid, message_id, state, outcome, at, attempts, first_failed_at, last_attempt_at FROM mail_seen;
DROP TABLE mail_seen;
ALTER TABLE mail_seen_new RENAME TO mail_seen;
