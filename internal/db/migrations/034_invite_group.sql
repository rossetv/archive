-- A group made so that one invite could name what its person sees; it goes with the invite if nobody joined it.
ALTER TABLE groups ADD COLUMN for_invite INTEGER NOT NULL DEFAULT 0;
