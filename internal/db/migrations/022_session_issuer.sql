-- Who made the passkey link a link session started from; 0 when nobody did.
ALTER TABLE sessions ADD COLUMN link_by INTEGER NOT NULL DEFAULT 0;
