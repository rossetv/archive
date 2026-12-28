-- Files that were this database's, which the nightly clean-up may remove once nothing refers to
-- them. A file that is not here was never known, or was written again after "at", and is left alone.
CREATE TABLE cleanable_files (
    sha256 TEXT PRIMARY KEY,
    at     INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TRIGGER documents_cleanable AFTER DELETE ON documents BEGIN
    INSERT INTO cleanable_files (sha256, at) VALUES (OLD.sha256, unixepoch())
    ON CONFLICT (sha256) DO UPDATE SET at = excluded.at;
END;
CREATE TRIGGER held_mail_cleanable AFTER DELETE ON held_mail BEGIN
    INSERT INTO cleanable_files (sha256, at) VALUES (OLD.blob_sha256, unixepoch())
    ON CONFLICT (sha256) DO UPDATE SET at = excluded.at;
END;
