-- A link made for one file holds its size and SHA-256; a link for another app holds neither.
ALTER TABLE upload_links ADD COLUMN size_bytes INTEGER;
ALTER TABLE upload_links ADD COLUMN sha256 TEXT CHECK ((sha256 IS NULL) = (size_bytes IS NULL));
