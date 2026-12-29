-- Clearer words offered for a rule that keeps causing questions about one detail.
CREATE TABLE rule_offers (
    id      INTEGER PRIMARY KEY,
    field   TEXT NOT NULL, -- the detail asked about
    subject TEXT NOT NULL, -- 'filing' for the numbered rules, else the attribute's key
    asked   BLOB NOT NULL, -- a hash of the rules the AI was given
    was     TEXT NOT NULL DEFAULT '',
    words   TEXT NOT NULL DEFAULT '',
    reason  TEXT NOT NULL DEFAULT '',
    papers  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(papers)), -- the documents whose questions the AI was given
    -- none: the AI had nothing to offer. waiting: offered while the rule reads was, so also
    -- after a use is undone. kept: the words in was are offered no others.
    state   TEXT NOT NULL CHECK (state IN ('none', 'waiting', 'kept')),
    at      INTEGER NOT NULL,
    UNIQUE (field, asked)
);
