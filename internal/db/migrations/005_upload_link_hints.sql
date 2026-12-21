-- Optional hints Claude gives when asking for a link: a file name and a collection.
ALTER TABLE upload_links ADD COLUMN filename TEXT NOT NULL DEFAULT '';
ALTER TABLE upload_links ADD COLUMN collection_id INTEGER REFERENCES collections(id) ON DELETE SET NULL;
