-- An older history entry keeps a collection's id only while that id still goes by the name it recorded.
UPDATE history SET old = json_set(old, '$.id', 0)
WHERE field = 'collection' AND old IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM collections c
      WHERE c.id = json_extract(history.old, '$.id')
        AND (c.name = json_extract(history.old, '$.name')
             -- Unnamed when nothing moved: the new value then speaks for it.
             OR json_extract(history.old, '$.name') = '' AND c.name = json_extract(history.new, '$.name'))
  );

UPDATE history SET new = json_set(new, '$.id', 0)
WHERE field = 'collection' AND new IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM collections c
      WHERE c.id = json_extract(history.new, '$.id') AND c.name = json_extract(history.new, '$.name')
  );
