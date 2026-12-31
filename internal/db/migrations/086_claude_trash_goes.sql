-- What Claude moves to the Trash goes after 30 days, as anybody's does, and nobody is asked. trash_from is where those
-- days count from in place of trashed_at, only for what was there before this: what a person had agreed to keeps its
-- day, and what still waited for that has its 30 days from now, or the first night would delete it for good.
ALTER TABLE documents ADD COLUMN trash_from INTEGER CHECK (trash_from IS NULL OR trashed_at IS NOT NULL);
UPDATE documents SET trash_from = COALESCE(agreed_at, unixepoch()) WHERE trashed_at IS NOT NULL AND trashed_via_claude = 1;
DROP INDEX documents_agreed_by;
ALTER TABLE documents DROP COLUMN agreed_by;
ALTER TABLE documents DROP COLUMN agreed_at;
