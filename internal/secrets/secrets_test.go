package secrets

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/db"
)

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func newStore(t *testing.T, d *db.DB, k Key) *Store {
	t.Helper()
	s, err := New(context.Background(), d, k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func key(b byte) (k Key) {
	for i := range k {
		k[i] = b
	}
	return
}

func TestRoundTripReplaceRemove(t *testing.T) {
	ctx := context.Background()
	s := newStore(t, openDB(t), key(1))
	if err := s.Set(ctx, AnthropicKey, AnthropicHost, "sk-one"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Use(ctx, AnthropicKey, AnthropicHost)
	if err != nil || got != "sk-one" {
		t.Fatalf("Use = %q, %v", got, err)
	}
	st, _ := s.Status(ctx, AnthropicKey)
	if !st.Set || st.NeedsReentry || st.Host != AnthropicHost || st.SetAt.IsZero() {
		t.Fatalf("status %+v", st)
	}
	if err := s.Set(ctx, AnthropicKey, AnthropicHost, "sk-two"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Use(ctx, AnthropicKey, AnthropicHost); got != "sk-two" {
		t.Fatalf("replace gave %q", got)
	}
	if err := s.Remove(ctx, AnthropicKey); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(ctx, AnthropicKey); st.Set {
		t.Fatal("still set after remove")
	}
	if _, err := s.Use(ctx, AnthropicKey, AnthropicHost); !errors.Is(err, ErrNeedsReentry) {
		t.Fatalf("Use after remove: %v", err)
	}
}

func TestPlaintextNotStored(t *testing.T) {
	d := openDB(t)
	s := newStore(t, d, key(1))
	_ = s.Set(context.Background(), OpenAIKey, OpenAIHost, "sk-visible-marker")
	var ct []byte
	if err := d.R.QueryRow(`SELECT ciphertext FROM secrets`).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), "sk-visible-marker") {
		t.Fatal("plaintext in ciphertext column")
	}
}

func TestUseRefusesOtherHost(t *testing.T) {
	ctx := context.Background()
	s := newStore(t, openDB(t), key(1))
	_ = s.Set(ctx, MailPassword, "mail.example.com", "pw")
	if _, err := s.Use(ctx, MailPassword, "evil.example.net"); !errors.Is(err, ErrHostMismatch) {
		t.Fatalf("got %v", err)
	}
}

func TestHostChangedClearsOnlyOnDifference(t *testing.T) {
	ctx := context.Background()
	s := newStore(t, openDB(t), key(1))
	_ = s.Set(ctx, MailPassword, "mail.example.com", "pw")
	_ = s.HostChanged(ctx, MailPassword, "mail.example.com")
	if st, _ := s.Status(ctx, MailPassword); !st.Set {
		t.Fatal("same host cleared the secret")
	}
	_ = s.HostChanged(ctx, MailPassword, "imap.example.org")
	if st, _ := s.Status(ctx, MailPassword); st.Set {
		t.Fatal("changed host kept the secret")
	}
}

func TestLostKeyNeedsReentryThenSetWorks(t *testing.T) {
	ctx := context.Background()
	d := openDB(t)
	s := newStore(t, d, key(1))
	_ = s.Set(ctx, OpenAIKey, OpenAIHost, "old")

	s2 := newStore(t, d, key(2))
	if !s2.KeyChanged {
		t.Fatal("key change not detected")
	}
	st, err := s2.Status(ctx, OpenAIKey)
	if err != nil || !st.Set || !st.NeedsReentry {
		t.Fatalf("status %+v, %v", st, err)
	}
	if _, err := s2.Use(ctx, OpenAIKey, OpenAIHost); !errors.Is(err, ErrNeedsReentry) {
		t.Fatalf("Use: %v", err)
	}
	if err := s2.Set(ctx, OpenAIKey, OpenAIHost, "new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.Use(ctx, OpenAIKey, OpenAIHost); got != "new" {
		t.Fatalf("got %q", got)
	}
	if s3 := newStore(t, d, key(2)); s3.KeyChanged {
		t.Fatal("same key reported as changed")
	}
}

func TestCiphertextCannotMoveBetweenNames(t *testing.T) {
	ctx := context.Background()
	d := openDB(t)
	s := newStore(t, d, key(1))
	_ = s.Set(ctx, AnthropicKey, "h.example.com", "secret-a")
	_ = s.Set(ctx, OpenAIKey, "h.example.com", "secret-b")
	err := d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE secrets SET ciphertext = (SELECT ciphertext FROM secrets WHERE name = ?) WHERE name = ?`, AnthropicKey, OpenAIKey)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Use(ctx, OpenAIKey, "h.example.com"); !errors.Is(err, ErrNeedsReentry) {
		t.Fatalf("swapped ciphertext decrypted: %v", err)
	}
}

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "archive.key")
	k, created, err := LoadOrCreateKey(path)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	st, _ := os.Stat(path)
	dst, _ := os.Stat(filepath.Dir(path))
	if st.Mode().Perm() != 0o600 || dst.Mode().Perm() != 0o700 || st.Size() != 32 {
		t.Fatalf("file %v %d, dir %v", st.Mode().Perm(), st.Size(), dst.Mode().Perm())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	k2, created, err := LoadOrCreateKey(path)
	if err != nil || created || k2 != k {
		t.Fatal("reload differs", created, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("perms not tightened: %v", st.Mode().Perm())
	}
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreateKey(path); err == nil {
		t.Fatal("wrong size accepted")
	}
}

func TestKeyNeverPrints(t *testing.T) {
	k := key(0x41)
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d"} {
		out := fmt.Sprintf(f, k) + fmt.Sprintf(f, &k) + fmt.Sprintf(f, struct{ K Key }{k})
		if strings.Contains(out, "65") || strings.Contains(out, "41") || strings.Contains(out, "AAAA") {
			t.Fatalf("%s leaks: %s", f, out)
		}
	}
}

func TestRepointingHostBreaksDecryption(t *testing.T) {
	ctx := context.Background()
	d := openDB(t)
	s := newStore(t, d, key(1))
	_ = s.Set(ctx, MailPassword, "mail.example.com", "pw")
	err := d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE secrets SET host = ? WHERE name = ?`, "evil.example.net", MailPassword)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Use(ctx, MailPassword, "evil.example.net"); !errors.Is(err, ErrNeedsReentry) {
		t.Fatalf("re-pointed host decrypted: %v", err)
	}
}

func TestKeyFileOfWrongSizeIsNamedAndKept(t *testing.T) {
	for _, content := range []string{"", "short"} {
		path := filepath.Join(t.TempDir(), "secret.key")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, created, err := LoadOrCreateKey(path)
		if err == nil || created || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "delete it") {
			t.Fatalf("content %q: err %v created %v", content, err, created)
		}
		if b, _ := os.ReadFile(path); string(b) != content {
			t.Fatalf("key file was overwritten: %q", b)
		}
	}
}

func TestASealedValueOpensOnlyUnderTheSameNameAndHost(t *testing.T) {
	d := openDB(t)
	s := newStore(t, d, key(1))
	sealed := s.Seal(PDFPassword, "1", "heron")
	if bytes.Contains(sealed, []byte("heron")) {
		t.Fatal("sealed in the clear")
	}
	if got, ok := s.Open(PDFPassword, "1", sealed); !ok || got != "heron" {
		t.Fatalf("opened %q, %v", got, ok)
	}
	for _, other := range []struct{ name, host string }{{PDFPassword, "2"}, {MailPassword, "1"}} {
		if got, ok := s.Open(other.name, other.host, sealed); ok || got != "" {
			t.Errorf("%s for %s opened it: %q", other.name, other.host, got)
		}
	}
}
