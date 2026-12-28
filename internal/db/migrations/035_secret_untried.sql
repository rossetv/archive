-- A key saved from now on is unproven until a call with it works; those already
-- there have been in use.
ALTER TABLE secrets ADD COLUMN untried INTEGER NOT NULL DEFAULT 0;
