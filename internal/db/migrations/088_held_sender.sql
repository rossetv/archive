-- The sender collection rules may act on, decided as a held mail came in, for the papers it gives once it is filed.
-- NULL for mail held before this: it is decided as it is filed.
ALTER TABLE held_mail ADD COLUMN verified_from TEXT;
