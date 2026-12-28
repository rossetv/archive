-- Claude's entries, newest first, for Activity to take the latest without reading the rest.
CREATE INDEX history_claude ON history(at) WHERE via_claude = 1;
-- Whether the field was marked as set by a person before the change, for its undo to
-- leave the mark as it was. NULL where that has to be worked out from earlier entries.
ALTER TABLE history ADD COLUMN was_set INTEGER CHECK (was_set IN (0, 1));
