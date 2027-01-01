CREATE TABLE pdf_passwords (
    id             INTEGER PRIMARY KEY,
    user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    ciphertext     BLOB NOT NULL,
    opened         INTEGER NOT NULL DEFAULT 0 CHECK (opened >= 0),
    last_opened_at INTEGER NOT NULL
);
CREATE INDEX pdf_passwords_user ON pdf_passwords(user_id);
-- A paper whose locked PDF was replaced by an unlocked one: the locked file's hash, by which it is
-- recognised when it is added again, and the password that opened it while that is remembered.
CREATE TABLE unlocked_papers (
    id          INTEGER PRIMARY KEY,
    document_id INTEGER NOT NULL UNIQUE REFERENCES documents(id) ON DELETE CASCADE,
    locked_sha  TEXT NOT NULL CHECK (length(locked_sha) = 64),
    password_id INTEGER REFERENCES pdf_passwords(id) ON DELETE SET NULL,
    at          INTEGER NOT NULL
);
CREATE INDEX unlocked_papers_sha ON unlocked_papers(locked_sha);
CREATE INDEX unlocked_papers_password ON unlocked_papers(password_id);
-- As the two triggers of 060 do for a deleted row: the file a paper had may go.
CREATE TRIGGER documents_file_cleanable AFTER UPDATE OF sha256 ON documents WHEN OLD.sha256 <> NEW.sha256 BEGIN
    INSERT INTO cleanable_files (sha256, at) VALUES (OLD.sha256, unixepoch())
    ON CONFLICT (sha256) DO UPDATE SET at = excluded.at;
END;
-- Whether the mail a paper came by was surely from its sender, decided as the mail came in.
-- Without it, no remembered password is tried on the paper.
ALTER TABLE documents ADD COLUMN mail_proven INTEGER NOT NULL DEFAULT 0 CHECK (mail_proven IN (0, 1));
-- The same of a held mail, for the papers it gives once it is filed.
ALTER TABLE held_mail ADD COLUMN mail_proven INTEGER NOT NULL DEFAULT 0 CHECK (mail_proven IN (0, 1));
