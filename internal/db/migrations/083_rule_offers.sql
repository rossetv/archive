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
    UNIQUE (field, asked),
    -- Only an offer that waits may hold what was written from documents.
    CHECK (state = 'waiting' OR (words = '' AND reason = '' AND papers = '[]'))
);

-- An offer may tell of the documents it was written from, so its words go with the
-- first of them that is deleted for good.
CREATE TRIGGER documents_rule_offers AFTER DELETE ON documents BEGIN
    UPDATE rule_offers SET state = 'none', was = '', words = '', reason = '', papers = '[]'
    WHERE state = 'waiting' AND EXISTS (SELECT 1 FROM json_each(papers) WHERE value = OLD.id);
END;
