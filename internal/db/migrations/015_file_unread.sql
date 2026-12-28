-- Asks for the collection rules to be applied once, at start, to the documents not yet read: the matching is in Go.
INSERT OR IGNORE INTO settings (key, value) SELECT 'upgrade.file_unread', 'true' WHERE EXISTS (SELECT 1 FROM documents);
