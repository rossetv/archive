package test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// authenticator is a software passkey: an ES256 key that signs what a browser
// would send, for the host of publicURL.
type authenticator struct {
	key     *ecdsa.PrivateKey
	credID  []byte
	counter uint32
}

var b64 = base64.RawURLEncoding

func newAuthenticator(t testing.TB) *authenticator {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{key: k, credID: id}
}

func clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": publicURL})
	return b
}

func rpHash() []byte {
	h := sha256.Sum256([]byte("archive.example.com"))
	return h[:]
}

func (a *authenticator) register(t testing.TB, challenge string) json.RawMessage {
	t.Helper()
	pub, err := a.key.PublicKey.Bytes()
	must(t, err)
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: pub[1:33], -3: pub[33:]})
	must(t, err)
	ad := append([]byte{}, rpHash()...)
	ad = append(ad, 0x01|0x04|0x40)
	ad = binary.BigEndian.AppendUint32(ad, a.counter)
	ad = append(ad, make([]byte, 16)...)
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(a.credID)))
	ad = append(ad, a.credID...)
	ad = append(ad, cose...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	must(t, err)
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.credID), "rawId": b64.EncodeToString(a.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(clientData("webauthn.create", challenge)),
			"attestationObject": b64.EncodeToString(att),
		},
	})
	return out
}

// assert answers a sign-in or step-up challenge; a user id adds the user handle
// a discoverable-credential sign-in carries.
func (a *authenticator) assert(challenge string, userID int64) json.RawMessage {
	a.counter++
	ad := append([]byte{}, rpHash()...)
	ad = append(ad, 0x01|0x04)
	ad = binary.BigEndian.AppendUint32(ad, a.counter)
	cd := clientData("webauthn.get", challenge)
	ch := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), ch[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	resp := map[string]any{
		"clientDataJSON":    b64.EncodeToString(cd),
		"authenticatorData": b64.EncodeToString(ad),
		"signature":         b64.EncodeToString(sig),
	}
	if userID != 0 {
		resp["userHandle"] = b64.EncodeToString(binary.BigEndian.AppendUint64(nil, uint64(userID)))
	}
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.credID), "rawId": b64.EncodeToString(a.credID), "type": "public-key", "response": resp,
	})
	return out
}
