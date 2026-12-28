-- Ids of people, groups and collections only go up and are never given twice.
CREATE TABLE ids_used (
    tbl  TEXT PRIMARY KEY,
    last INTEGER NOT NULL
) WITHOUT ROWID;

INSERT INTO ids_used (tbl, last)
SELECT 'users', COALESCE(MAX(id), 0) FROM (
    SELECT id FROM users
    UNION ALL SELECT link_by FROM sessions
    UNION ALL SELECT user_id FROM security_log
    UNION ALL SELECT json_extract(detail, '$.user') FROM security_log
    UNION ALL SELECT json_extract(payload, '$.by') FROM links
    UNION ALL SELECT CAST(value AS INTEGER) FROM collection_rules WHERE kind = 'brought_by');

INSERT INTO ids_used (tbl, last)
SELECT 'groups', COALESCE(MAX(id), 0) FROM (
    SELECT id FROM groups
    UNION ALL SELECT json_extract(detail, '$.group') FROM security_log
    UNION ALL SELECT j.value FROM links, json_each(links.payload, '$.group_ids') j);

INSERT INTO ids_used (tbl, last)
SELECT 'collections', COALESCE(MAX(id), 0) FROM (
    SELECT id FROM collections
    UNION ALL SELECT json_extract(old, '$.id') FROM history WHERE field = 'collection'
    UNION ALL SELECT json_extract(old, '$.now.id') FROM history WHERE field = 'collection'
    UNION ALL SELECT json_extract(new, '$.id') FROM history WHERE field = 'collection');

CREATE TRIGGER users_id_used AFTER INSERT ON users BEGIN
    UPDATE ids_used SET last = max(last, NEW.id) WHERE tbl = 'users';
END;
CREATE TRIGGER groups_id_used AFTER INSERT ON groups BEGIN
    UPDATE ids_used SET last = max(last, NEW.id) WHERE tbl = 'groups';
END;
CREATE TRIGGER collections_id_used AFTER INSERT ON collections BEGIN
    UPDATE ids_used SET last = max(last, NEW.id) WHERE tbl = 'collections';
END;
