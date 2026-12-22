-- The content of a held message, so that meeting it again does not hold it twice.
ALTER TABLE mail_seen ADD COLUMN sha256 TEXT NOT NULL DEFAULT '';
