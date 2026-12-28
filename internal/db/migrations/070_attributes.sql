-- Sender, type, people, tags and note become attributes like any a household adds. Their
-- values, links, ids and history stay where they are.

-- An id of a sender, type, tag or person is never given out twice: what remembers a value
-- by its id (changes, held doubts, history) could otherwise come to mean another.
CREATE TABLE senders_new (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
INSERT INTO senders_new SELECT id, name FROM senders;
DROP TABLE senders;
ALTER TABLE senders_new RENAME TO senders;

CREATE TABLE types_new (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
INSERT INTO types_new SELECT id, name FROM types;
DROP TABLE types;
ALTER TABLE types_new RENAME TO types;

CREATE TABLE tags_new (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
INSERT INTO tags_new SELECT id, name FROM tags;
DROP TABLE tags;
ALTER TABLE tags_new RENAME TO tags;

CREATE TABLE people_new (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
INSERT INTO people_new SELECT id, name FROM people;
DROP TABLE people;
ALTER TABLE people_new RENAME TO people;

-- The count of each starts above every id ever seen, not only the ones still in use.
DELETE FROM sqlite_sequence WHERE name IN ('senders', 'types', 'tags', 'people');
WITH lists (name, kind, field) AS (
    VALUES ('senders', 'sender', 'sender'), ('types', 'type', 'type'), ('tags', 'tag', 'tags'), ('people', 'person', 'person')
), used (name, id) AS (
    SELECT 'senders', id FROM senders
    UNION ALL SELECT 'types', id FROM types
    UNION ALL SELECT 'tags', id FROM tags
    UNION ALL SELECT 'people', id FROM people
    UNION ALL SELECT l.name, c.old_id FROM lists l JOIN value_changes c ON c.kind = l.kind
    UNION ALL SELECT l.name, c.new_id FROM lists l JOIN value_changes c ON c.kind = l.kind
    UNION ALL SELECT l.name, j.value FROM lists l JOIN history h ON h.field = l.field JOIN json_tree(h.old) j WHERE j.key = 'id'
    UNION ALL SELECT l.name, j.value FROM lists l JOIN history h ON h.field = l.field JOIN json_tree(h.new) j WHERE j.key = 'id'
)
INSERT INTO sqlite_sequence (name, seq)
SELECT l.name, COALESCE(max(u.id), 0) FROM lists l LEFT JOIN used u ON u.name = l.name GROUP BY l.name;

-- A row is never removed, so that a key is never used again.
CREATE TABLE attributes (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    key         TEXT NOT NULL UNIQUE,
    builtin     TEXT UNIQUE CHECK (builtin IN ('sender', 'type', 'person', 'tag', 'note', 'account', 'amount', 'due', 'expires', 'about', 'number')),
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('one', 'several', 'id', 'text', 'date', 'amount')),
    rule        TEXT NOT NULL DEFAULT '',
    line        TEXT NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    ask         INTEGER NOT NULL DEFAULT 0 CHECK (ask IN (0, 1)),
    everywhere  INTEGER NOT NULL DEFAULT 1 CHECK (everywhere IN (0, 1)),
    on_rows     INTEGER NOT NULL DEFAULT 0 CHECK (on_rows IN (0, 1)),
    position    INTEGER NOT NULL,
    made_at     INTEGER NOT NULL,
    deleted_at  INTEGER,
    merged_into INTEGER REFERENCES attributes(id),
    cleared_at  INTEGER
);
CREATE UNIQUE INDEX attributes_on_rows ON attributes(on_rows) WHERE on_rows = 1;

INSERT INTO attributes (key, builtin, name, kind, rule, line, enabled, ask, on_rows, position, made_at)
SELECT key, key, name, kind, rule, line, enabled, ask, on_rows, position, 0 FROM (
    SELECT 'sender' AS key, 'Sender' AS name, 'one' AS kind, 'The sender is the organisation or person that issued the document, not the one it is addressed to. Use the short everyday name of an organisation ("Acme Energy", not "Acme Energy Holdings Ltd"). Reuse an existing sender when it is the same organisation, even if the document spells it differently.' AS rule, 'Who it is from, such as Acme Energy' AS line, 1 AS enabled, 1 AS ask, 0 AS on_rows, 1 AS position
    UNION ALL SELECT 'type', 'Type', 'one', 'Pick one type that says what kind of document it is, in one or two words, such as Invoice, Receipt, Bank statement, Payslip, Contract, Letter, Certificate, Insurance policy, Tax return, Medical report, Manual, Warranty or Ticket. Reuse an existing type when one fits, with the same spelling and capital letters.', 'What it is, such as a bill, a letter or a contract', 1, 1, 0, 2
    UNION ALL SELECT 'person', 'People', 'several', 'The people are those the document is mainly about or issued to, such as the policy holder, the patient or the employee. Name several only when the document is about each of them, such as two owners named on a contract, not everybody it mentions, such as a doctor, an agent or someone who only signs it. Reuse an existing person when the name matches. Name nobody for documents about a household or a company, or when no one is named.', 'Who it is about, such as Alex or Sam', 1, 1, 0, 3
    UNION ALL SELECT 'tag', 'Tags', 'several', 'Add a few tags, usually two to five, for subjects a person might browse by, such as Utilities, Tax, Health, Car, Home or Travel. Reuse existing tags before creating a new one, and do not repeat the type or the sender as a tag.', 'Subjects to browse by, such as utilities or tax', 1, 0, 0, 4
    UNION ALL SELECT 'note', 'Note', 'text', 'One short line worth remembering that the title does not say, such as a guarantee, a condition or what has to be done. Leave it empty when nothing stands out.', 'A line on what matters in it', 1, 0, 0, 5
    UNION ALL SELECT 'account', 'Account', 'id', 'The number or ID the household has with whoever sent the document, which comes back on their later letters, such as an account, customer, policy, contract or membership number. Give the main one, and any other of these that is printed. Not the number of this one document, such as an invoice number, and not a phone or tax number or a bank account to pay into.', 'Your number or ID with a provider, such as ' || replace('Acme Energy · 1234 5678', ' ', char(160)), 0, 1, 0, 6
    UNION ALL SELECT 'amount', 'Amount', 'amount', 'What the document comes to, as printed: the total of a bill or a receipt, or the net pay of a payslip. One amount, with tax. Leave it empty when it has no total of its own, such as a letter that only mentions prices.', 'What it comes to, such as €84.20', 0, 0, 1, 7
    UNION ALL SELECT 'due', 'Due', 'date', 'The last day to pay, answer or act, when the document prints one. Not the date of the document, and not a day worked out from words such as "within 30 days".', 'When to pay or answer by', 0, 0, 0, 8
    UNION ALL SELECT 'expires', 'Expires', 'date', 'The day the thing itself runs out or has to be renewed, such as a passport, an insurance policy, a warranty or a ticket. Leave it empty when no such day is printed.', 'When it runs out, such as a passport or a warranty', 0, 0, 0, 9
    UNION ALL SELECT 'about', 'About', 'one', 'The one thing of the household the document concerns, such as a vehicle, a home, an appliance or a pet, by a short everyday name such as Car, Flat or Boiler. Not a person, a company or a subject. Leave it empty when it is about no such thing.', 'The thing it concerns, such as the car or the flat', 0, 0, 0, 10
    UNION ALL SELECT 'number', 'Number', 'text', 'The document''s own number as printed, such as an invoice, receipt, order or certificate number. Not an account or customer number that comes back on other documents.', 'The document’s own number, such as an invoice number', 0, 0, 0, 11
) ORDER BY position;

-- What a default rule said about one field is now that attribute's own rule. Where the
-- list no longer holds the default, the household changed or deleted it: the list stays
-- as it is and the attribute gets only its short line, so that nothing deleted comes
-- back and nothing is said twice.
CREATE TEMP TABLE moved_rules (builtin TEXT NOT NULL, text TEXT NOT NULL);
INSERT INTO moved_rules SELECT builtin, 'Senders: ' || rule FROM attributes WHERE builtin = 'sender';
INSERT INTO moved_rules SELECT builtin, 'Document types: ' || rule FROM attributes WHERE builtin = 'type';
INSERT INTO moved_rules SELECT builtin, 'People: ' || rule FROM attributes WHERE builtin = 'person';
INSERT INTO moved_rules SELECT builtin, 'Tags: ' || rule FROM attributes WHERE builtin = 'tag';
-- The People rule as it first shipped, which libraries still hold.
INSERT INTO moved_rules VALUES ('person', 'People: The person is the individual the document is mainly about or issued to, such as the policy holder, the patient or the employee. Reuse an existing person when the name matches. Leave it empty for documents about a household or a company, or when no one is named.');

UPDATE attributes SET rule = line || '.'
WHERE builtin IN (SELECT builtin FROM moved_rules)
  AND NOT EXISTS (SELECT 1 FROM classification_rules r JOIN moved_rules m ON r.text = m.text WHERE m.builtin = attributes.builtin);
DELETE FROM classification_rules WHERE text IN (SELECT text FROM moved_rules);
DROP TABLE moved_rules;

-- With everywhere = 0 and no row, an attribute applies in no collection.
CREATE TABLE attribute_collections (
    attribute_id  INTEGER NOT NULL REFERENCES attributes(id) ON DELETE CASCADE,
    collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    PRIMARY KEY (attribute_id, collection_id)
) WITHOUT ROWID;
CREATE INDEX attribute_collections_collection ON attribute_collections(collection_id);

-- The names of an added list, and the accounts, whose name is one of their IDs as shown.
CREATE TABLE attribute_values (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    name         TEXT NOT NULL COLLATE NOCASE,
    own_name     TEXT NOT NULL DEFAULT '',
    UNIQUE (attribute_id, name),
    UNIQUE (attribute_id, id)
);

CREATE TABLE attribute_ids (
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    norm         TEXT NOT NULL,
    value_id     INTEGER NOT NULL,
    shown        TEXT NOT NULL,
    PRIMARY KEY (attribute_id, norm),
    FOREIGN KEY (attribute_id, value_id) REFERENCES attribute_values(attribute_id, id) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX attribute_ids_value ON attribute_ids(attribute_id, value_id);

-- The other names a value of a list attribute is written as. The value is in the table
-- of its attribute, so no foreign key can reach it: the triggers below drop the names.
CREATE TABLE attribute_aliases (
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    name         TEXT NOT NULL COLLATE NOCASE,
    value_id     INTEGER NOT NULL,
    batch        TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (attribute_id, name)
) WITHOUT ROWID;
CREATE INDEX attribute_aliases_value ON attribute_aliases(attribute_id, value_id);

CREATE TRIGGER senders_aliases AFTER DELETE ON senders BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'sender');
END;
CREATE TRIGGER types_aliases AFTER DELETE ON types BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'type');
END;
CREATE TRIGGER tags_aliases AFTER DELETE ON tags BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'tag');
END;
CREATE TRIGGER people_aliases AFTER DELETE ON people BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = (SELECT id FROM attributes WHERE builtin = 'person');
END;
CREATE TRIGGER attribute_values_aliases AFTER DELETE ON attribute_values BEGIN
    DELETE FROM attribute_aliases WHERE value_id = OLD.id AND attribute_id = OLD.attribute_id;
END;

-- one is 1 for the kinds that hold a single value, so that the database refuses a second.
-- The kind of an attribute never changes, so the copy cannot drift.
CREATE TABLE document_values (
    document_id  INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    value_id     INTEGER NOT NULL,
    one          INTEGER NOT NULL CHECK (one IN (0, 1)),
    printed      TEXT NOT NULL DEFAULT '', -- the ID as read on this document
    PRIMARY KEY (document_id, attribute_id, value_id),
    FOREIGN KEY (attribute_id, value_id) REFERENCES attribute_values(attribute_id, id) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX document_values_value ON document_values(attribute_id, value_id, document_id);
CREATE UNIQUE INDEX document_values_one ON document_values(document_id, attribute_id) WHERE one = 1;

-- Free text and a date (YYYY-MM-DD) are in text; an amount is in thousandths with its ISO code.
CREATE TABLE document_details (
    document_id  INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    text         TEXT,
    amount       INTEGER,
    currency     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (document_id, attribute_id)
) WITHOUT ROWID;
CREATE INDEX document_details_text ON document_details(attribute_id, text);
CREATE INDEX document_details_amount ON document_details(attribute_id, amount);

-- An added attribute set by a person; a row can stand with no value.
CREATE TABLE document_by_hand (
    document_id  INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    PRIMARY KEY (document_id, attribute_id)
) WITHOUT ROWID;

CREATE TABLE attribute_changes (
    id           INTEGER PRIMARY KEY,
    batch        TEXT NOT NULL UNIQUE,
    at           INTEGER NOT NULL,
    user_id      INTEGER REFERENCES users(id) ON DELETE SET NULL,
    via_claude   INTEGER NOT NULL CHECK (via_claude IN (0, 1)),
    action       TEXT NOT NULL CHECK (action IN ('add', 'edit', 'delete', 'merge', 'put_back', 'undo')),
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    into_id      INTEGER REFERENCES attributes(id),
    name         TEXT NOT NULL,
    into_name    TEXT,
    old          TEXT CHECK (old IS NULL OR json_valid(old)),
    new          TEXT CHECK (new IS NULL OR json_valid(new)),
    documents    INTEGER NOT NULL DEFAULT 0,
    undone_at    INTEGER
);
CREATE INDEX attribute_changes_user ON attribute_changes(user_id, at);

-- What the undo of a merge of attributes has to take back.
CREATE TABLE attribute_moves (
    batch       TEXT NOT NULL,
    what        TEXT NOT NULL CHECK (what IN ('value', 'detail', 'made', 'id', 'alias')),
    document_id INTEGER REFERENCES documents(id) ON DELETE CASCADE,
    value_id    INTEGER,
    was         TEXT CHECK (was IS NULL OR json_valid(was))
);
CREATE INDEX attribute_moves_batch ON attribute_moves(batch);
CREATE INDEX attribute_moves_document ON attribute_moves(document_id);

CREATE TABLE form_trials (
    provider TEXT NOT NULL,
    model    TEXT NOT NULL,
    form     BLOB NOT NULL, -- a hash of the form
    ok       INTEGER NOT NULL CHECK (ok IN (0, 1)),
    message  TEXT NOT NULL DEFAULT '',
    at       INTEGER NOT NULL,
    PRIMARY KEY (provider, model, form)
) WITHOUT ROWID;

CREATE TABLE attribute_fills (
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    document_id  INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    tries        INTEGER NOT NULL DEFAULT 0,
    after        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (attribute_id, document_id)
) WITHOUT ROWID;
CREATE INDEX attribute_fills_document ON attribute_fills(document_id);

-- The questions of a document set ready because what it waited for was switched off.
CREATE TABLE held_questions (
    document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
    step        TEXT NOT NULL,
    reason      TEXT NOT NULL,
    doubts      TEXT NOT NULL,
    doubt       INTEGER NOT NULL,
    held_at     INTEGER NOT NULL
);

-- kind is now any attribute's key, and extra holds what a change to one needs beside it.
CREATE TABLE value_changes_new (
    id         INTEGER PRIMARY KEY,
    batch      TEXT NOT NULL UNIQUE,
    at         INTEGER NOT NULL,
    user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
    via_claude INTEGER NOT NULL CHECK (via_claude IN (0, 1)),
    kind       TEXT NOT NULL,
    action     TEXT NOT NULL CHECK (action IN ('rename', 'merge', 'delete', 'undo')),
    old_id     INTEGER NOT NULL,
    old_name   TEXT NOT NULL,
    new_id     INTEGER,
    new_name   TEXT,
    documents  INTEGER NOT NULL,
    undone_at  INTEGER,
    extra      TEXT CHECK (extra IS NULL OR json_valid(extra))
);
INSERT INTO value_changes_new (id, batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents, undone_at)
SELECT id, batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents, undone_at FROM value_changes;
DROP TABLE value_changes;
ALTER TABLE value_changes_new RENAME TO value_changes;
CREATE INDEX value_changes_user ON value_changes(user_id, at);

CREATE TABLE rule_advice_new (
    list      TEXT NOT NULL CHECK (list IN ('filing', 'collection', 'attribute')),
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
INSERT INTO rule_advice_new SELECT list, words, verdict, reason, rewrite, note, kept, abilities, tried, judged_in, tried_in, at FROM rule_advice;
DROP TABLE rule_advice;
ALTER TABLE rule_advice_new RENAME TO rule_advice;
