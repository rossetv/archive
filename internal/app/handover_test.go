package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/handover"
	"github.com/rossetv/archive/internal/seclog"
)

func TestAListedAppIsSentAStoredDocumentOverMCP(t *testing.T) {
	ctx := context.Background()
	got := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(other.Close)
	f := newFixture(t, func(c *Config) {
		c.Handover = []handover.Target{{Prefix: "https://budget.example.com/drop#", Inside: other.URL + "/drop"}}
	})
	sha, size, err := f.app.Files.Put(ctx, strings.NewReader("%PDF-1.7 a bill"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, size, source, created_at, updated_at)
		SELECT id, ?, 'Bill', 'ready', 'bill.pdf', 'application/pdf', ?, ?, 'upload', 1, 1 FROM collections WHERE is_default`, f.alex.UserID, sha, size)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := res.LastInsertId()
	token, h := auth.NewToken()
	if _, err = f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, name, created_at) VALUES ('c1', 'Claude', ?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err = f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, expires_at) VALUES ('access', ?, 'f1', 'c1', ?, ?)`,
		h, f.alex.UserID, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"copy_document_to_app","arguments":{"id":%d,"link":"https://budget.example.com/drop#abcdefghijklmnopqrstuvwxyz012345"}}}`, doc)
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, req)
	select {
	case sent := <-got:
		if sent != "%PDF-1.7 a bill" {
			t.Errorf("sent %q", sent)
		}
	default:
		t.Fatalf("nothing sent: %d %s", rec.Code, rec.Body)
	}
	if n := f.securityKinds(t, seclog.DocumentCopied); n != 1 {
		t.Errorf("copy logged %d times", n)
	}
}
