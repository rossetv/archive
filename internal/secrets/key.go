// Package secrets stores API keys and passwords encrypted in the database.
//
// A saved secret can be replaced or removed but never read back: Status says
// whether one is set, and only Use, for code about to send it to its host,
// returns the plaintext.
//
// The encryption key lives in a separate file (see LoadOrCreateKey). That
// protects a copy of the database on its own: a leaked backup or database file
// does not reveal the secrets. It does not protect against someone who has both
// the database and the key file, or who can read the memory of the running
// process, since the process holds the key and decrypts secrets to use them.
package secrets

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const keySize = 32

// Key is the AES-256 key. It never prints its bytes.
type Key [keySize]byte

const redacted = "secrets.Key(redacted)"

func (Key) String() string   { return redacted }
func (Key) GoString() string { return redacted }

// Format redacts the key for every fmt verb.
func (Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// LoadOrCreateKey reads the key file at path, creating it with fresh random
// bytes when it does not exist. A file of the wrong size is an error; one
// readable by others is tightened to 0600.
func LoadOrCreateKey(path string) (k Key, created bool, err error) {
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(b) != keySize {
			return k, false, fmt.Errorf("secrets: the key file %s has %d bytes, not %d, and was left as it is; restore it from a backup, or delete it to start with a new key (saved keys and passwords then have to be entered again)", path, len(b), keySize)
		}
		copy(k[:], b)
		if st, err := os.Stat(path); err == nil && st.Mode().Perm() != 0o600 {
			if err := os.Chmod(path, 0o600); err != nil {
				return Key{}, false, fmt.Errorf("secrets: tighten key file permissions: %w", err)
			}
		}
		return k, false, nil
	case !errors.Is(err, os.ErrNotExist):
		return k, false, fmt.Errorf("secrets: read key file: %w", err)
	}

	if _, err := rand.Read(k[:]); err != nil {
		return Key{}, false, fmt.Errorf("secrets: generate key: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Key{}, false, fmt.Errorf("secrets: create key dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".key-*") // CreateTemp makes the file 0600
	if err != nil {
		return Key{}, false, fmt.Errorf("secrets: create key file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(k[:]); err != nil {
		_ = tmp.Close()
		return Key{}, false, fmt.Errorf("secrets: write key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return Key{}, false, fmt.Errorf("secrets: sync key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Key{}, false, fmt.Errorf("secrets: close key file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return Key{}, false, fmt.Errorf("secrets: install key file: %w", err)
	}
	return k, true, nil
}
