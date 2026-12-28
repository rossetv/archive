-- The pages still to be read, as a JSON list. A page with no stored text was never read.
ALTER TABLE documents ADD COLUMN missed_pages TEXT NOT NULL DEFAULT '[]';
UPDATE documents SET missed_pages = (
    WITH RECURSIVE n(page) AS (VALUES (1) UNION ALL SELECT page + 1 FROM n WHERE page < documents.pages)
    SELECT json_group_array(page) FROM n
    WHERE NOT EXISTS (SELECT 1 FROM pages g WHERE g.document_id = documents.id AND g.page = n.page))
WHERE pages > (SELECT COUNT(*) FROM pages g WHERE g.document_id = documents.id);
