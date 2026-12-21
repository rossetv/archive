-- Mail the inbox saw but did not file, kept for a week so an admin can see why.
CREATE TABLE mail_skipped (
    id        INTEGER PRIMARY KEY,
    at        INTEGER NOT NULL,
    from_addr TEXT NOT NULL DEFAULT '',
    subject   TEXT NOT NULL DEFAULT '',
    outcome   TEXT NOT NULL,
    ref       TEXT NOT NULL
);
CREATE UNIQUE INDEX mail_skipped_ref ON mail_skipped(ref);
CREATE INDEX mail_skipped_at ON mail_skipped(at);
