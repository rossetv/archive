-- How many documents a held message has already given: filing one can stop halfway.
ALTER TABLE held_mail ADD COLUMN filed INTEGER NOT NULL DEFAULT 0;
