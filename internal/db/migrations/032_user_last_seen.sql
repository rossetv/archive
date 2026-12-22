-- When each person last came through the gateway; 0 is never. The security log is cleared in time, so it cannot say.
ALTER TABLE users ADD COLUMN last_seen_at INTEGER NOT NULL DEFAULT 0;
-- Only entries since the account was made are its own.
UPDATE users SET last_seen_at = COALESCE((SELECT max(at) FROM security_log
    WHERE user_id = users.id AND at >= users.created_at AND kind IN ('signin', 'claude_connected')), 0);
