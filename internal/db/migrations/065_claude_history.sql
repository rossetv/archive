-- Claude's entries, newest first, for Activity to take the latest without reading the rest.
CREATE INDEX history_claude ON history(at) WHERE via_claude = 1;
