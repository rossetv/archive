package app

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"

	"github.com/rossetv/archive/internal/secrets"
)

// sealer encrypts small values at rest with the install's key, bound to a name.
type sealer struct{ gcm cipher.AEAD }

func newSealer(k secrets.Key) (*sealer, error) {
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return &sealer{gcm: g}, nil
}

func (s *sealer) Seal(name string, plain []byte) ([]byte, error) {
	nonce := make([]byte, s.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.gcm.Seal(nonce, nonce, plain, []byte(name)), nil
}

func (s *sealer) Open(name string, ct []byte) ([]byte, error) {
	n := s.gcm.NonceSize()
	if len(ct) < n {
		return nil, errors.New("app: sealed value too short")
	}
	return s.gcm.Open(nil, ct[:n], ct[n:], []byte(name))
}
