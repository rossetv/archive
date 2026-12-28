package dbtest

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// The driver itself, not db.Open, which would upgrade the copy.
func TestBeforeAttributesIsTheDescribedDatabaseAtVersion69(t *testing.T) {
	t.Parallel()
	d, err := sql.Open("sqlite", "file:"+BeforeAttributes(t)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, c := range []struct {
		query string
		want  int
	}{
		{`SELECT max(version) FROM schema_migrations`, 69},
		{`SELECT count(*) FROM documents`, 58},
		{`SELECT count(*) FROM documents WHERE trashed_at IS NOT NULL`, 10},
		{`SELECT count(*) FROM senders`, 13},
		{`SELECT count(*) FROM types`, 9},
		{`SELECT count(*) FROM tags`, 16},
		{`SELECT count(*) FROM people`, 5},
		{`SELECT count(*) FROM document_tags`, 82},
		{`SELECT count(*) FROM document_people`, 62},
		{`SELECT count(*) FROM history`, 276},
		{`SELECT count(*) FROM value_changes`, 41},
		{`SELECT count(*) FROM value_changes WHERE via_claude`, 3},
		{`SELECT count(*) FROM classification_rules`, 8},
		{`SELECT count(*) FROM rule_advice`, 3},
		// The repository is public: nothing that signs anyone or anything in.
		{`SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM stepup_grants) + (SELECT count(*) FROM links)
			+ (SELECT count(*) FROM passkeys) + (SELECT count(*) FROM passkey_ceremonies) + (SELECT count(*) FROM oauth_codes)
			+ (SELECT count(*) FROM oauth_tokens) + (SELECT count(*) FROM oauth_clients) + (SELECT count(*) FROM secrets)
			+ (SELECT count(*) FROM upload_links) + (SELECT count(*) FROM settings WHERE key = 'secrets_key_check')
			+ (SELECT count(*) FROM users WHERE password_hash IS NOT NULL OR totp_secret_enc IS NOT NULL)`, 0},
	} {
		var got int
		if err := d.QueryRow(c.query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", c.query, err)
		}
		if got != c.want {
			t.Errorf("%s = %d, want %d", c.query, got, c.want)
		}
	}
}
