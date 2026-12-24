-- The AI's verdict on a plain-language rule, kept by the hash of the rule's
-- words so that it outlives the rule being moved or saved anew.
CREATE TABLE rule_advice (
    list      TEXT NOT NULL CHECK (list IN ('filing', 'collection')),
    words     BLOB NOT NULL,
    verdict   TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'works', 'improve', 'broken')),
    reason    TEXT NOT NULL DEFAULT '',
    rewrite   TEXT NOT NULL DEFAULT '',
    note      TEXT NOT NULL DEFAULT '',
    kept      INTEGER NOT NULL DEFAULT 0 CHECK (kept IN (0, 1)),
    abilities INTEGER NOT NULL DEFAULT 0, -- of the verdict
    tried     INTEGER NOT NULL DEFAULT 0, -- abilities at the last attempt
    -- Set where the verdict rests on another rule: the hash of the whole list it
    -- was judged in, and of the list at the last attempt.
    judged_in BLOB,
    tried_in  BLOB,
    at        INTEGER NOT NULL,
    PRIMARY KEY (list, words)
) WITHOUT ROWID;
