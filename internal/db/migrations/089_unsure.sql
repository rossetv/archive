-- What to do with a detail the AI is unsure of has three answers now, in place of whether to ask.
ALTER TABLE attributes ADD COLUMN unsure TEXT NOT NULL DEFAULT 'guess' CHECK (unsure IN ('guess', 'ask', 'leave'));
-- A new Archive has nothing chosen yet, so all of it guesses.
UPDATE attributes SET unsure = CASE WHEN ask = 1 OR NOT EXISTS (SELECT 1 FROM users) THEN 'guess' ELSE 'leave' END;
ALTER TABLE attributes DROP COLUMN ask;

-- The record of edits says the same, so that an undo gives what this update would have given.
UPDATE attribute_changes
SET old = json_remove(json_set(old, '$.unsure', iif(json_extract(old, '$.ask'), 'guess', 'leave')), '$.ask')
WHERE json_extract(old, '$.ask') IS NOT NULL;
UPDATE attribute_changes
SET new = json_remove(json_set(new, '$.unsure', iif(json_extract(new, '$.ask'), 'guess', 'leave')), '$.ask')
WHERE json_extract(new, '$.ask') IS NOT NULL;
