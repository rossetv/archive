-- Two rules that clash, or ask for the same thing, as the AI found them, kept by
-- the hashes of their words so that a pair follows its rules when they move.
CREATE TABLE rule_pairs (
    list          TEXT NOT NULL,
    a             BLOB NOT NULL,
    b             BLOB NOT NULL,
    -- clash, same, or exception_a or exception_b: that rule departs from the
    -- other, broader one, which is a clash only while it stands below it.
    kind          TEXT NOT NULL,
    quote_a       TEXT NOT NULL,
    quote_b       TEXT NOT NULL,
    reason        TEXT NOT NULL,
    -- What is offered: new wording, one rule in place of both, or a question.
    rewrite_a     TEXT NOT NULL DEFAULT '',
    rewrite_b     TEXT NOT NULL DEFAULT '',
    merged        TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT '',
    question      TEXT NOT NULL DEFAULT '', -- the first question, never cleared
    answers       TEXT NOT NULL DEFAULT '[]',
    asked         TEXT NOT NULL DEFAULT '[]', -- questions with the answers given
    next_question TEXT NOT NULL DEFAULT '', -- the second, while it waits
    next_answers  TEXT NOT NULL DEFAULT '[]',
    kept          INTEGER NOT NULL DEFAULT 0 CHECK (kept IN (0, 1)),
    at            INTEGER NOT NULL,
    PRIMARY KEY (list, a, b)
) WITHOUT ROWID;

-- What the background checks go by: failed tries, when the next may be, and
-- words that need a look for clashes only.
ALTER TABLE rule_advice ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rule_advice ADD COLUMN retry_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rule_advice ADD COLUMN pairs_due INTEGER NOT NULL DEFAULT 0;

-- Only filing gained something to check: a verdict on a collection's or an
-- attribute's rule still counts, and so does its keep.
UPDATE rule_advice SET abilities = 3, tried = CASE tried WHEN 2 THEN 3 ELSE tried END
WHERE list IN ('collection', 'attribute') AND verdict <> '' AND abilities = 2;

-- Advice resting on another rule was written when the lower one won.
DELETE FROM rule_advice WHERE list = 'filing' AND judged_in IS NOT NULL;
