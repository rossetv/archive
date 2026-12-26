-- Held mail is judged by the rules of the kind of inbox it came through.
ALTER TABLE held_mail ADD COLUMN kind TEXT NOT NULL DEFAULT 'imap';
-- Confirmation emails still to be sent; a row goes once it is sent or given up.
CREATE TABLE confirmations (
    id       INTEGER PRIMARY KEY,
    ref      TEXT NOT NULL UNIQUE,
    user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    subject  TEXT NOT NULL,
    -- The address of the inbox that the message came to, never whom to write to.
    inbox_addr TEXT NOT NULL,
    files    TEXT NOT NULL CHECK (json_valid(files)),
    at       INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_at  INTEGER NOT NULL DEFAULT 0
);
-- What last kept confirmations from being sent, until one gets through.
CREATE TABLE confirmation_problem (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    at      INTEGER NOT NULL,
    message TEXT NOT NULL
);
