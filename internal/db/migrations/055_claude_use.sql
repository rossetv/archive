-- Who has connected Claude. Behind a gateway Archive holds no connection of its own that could say.
CREATE TABLE claude_use (
    user_id   INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    since     INTEGER NOT NULL,
    last_used INTEGER NOT NULL
);

-- Gateway connections the security log still holds are known already, so are not new ones.
INSERT INTO claude_use (user_id, since, last_used)
SELECT u.id, min(l.at), max(l.at) FROM security_log l JOIN users u ON u.id = l.user_id
WHERE l.kind = 'claude_connected' AND json_extract(l.detail, '$.via') = 'cloudflare'
    AND (SELECT json_extract(value, '$.mode') FROM settings WHERE key = 'signin') = 'cloudflare'
    AND u.email NOT LIKE 'removed-%@removed.invalid'
GROUP BY u.id;
