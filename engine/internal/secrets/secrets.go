// Package secrets opens the AES-256-GCM envelopes the web app writes for notification channel
// secrets. Format (protocol/PROTOCOL.md):
// v1:<base64url nonce>:<base64url ciphertext||tag>, key = SHA-256(WARPDOCK_INTERNAL_KEY).
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

var errFormat = errors.New("secrets: malformed envelope")

type Box struct{ key [32]byte }

func New(keyText string) *Box { return &Box{key: sha256.Sum256([]byte(keyText))} }

func (b *Box) aead() cipher.AEAD {
	block, _ := aes.NewCipher(b.key[:]) // 32-byte key never errors
	gcm, _ := cipher.NewGCM(block)
	return gcm
}

func (b *Box) Seal(plaintext string) (string, error) {
	gcm := b.aead()
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	enc := base64.RawURLEncoding
	return "v1:" + enc.EncodeToString(nonce) + ":" + enc.EncodeToString(ct), nil
}

func (b *Box) Open(envelope string) (string, error) {
	parts := strings.Split(envelope, ":")
	if len(parts) != 3 || parts[0] != "v1" {
		return "", errFormat
	}
	enc := base64.RawURLEncoding
	nonce, err1 := enc.DecodeString(parts[1])
	ct, err2 := enc.DecodeString(parts[2])
	gcm := b.aead()
	if err1 != nil || err2 != nil || len(nonce) != gcm.NonceSize() {
		return "", errFormat
	}
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", errors.New("secrets: cannot decrypt (wrong WARPDOCK_INTERNAL_KEY?)")
	}
	return string(pt), nil
}

// OpenJSON decrypts an envelope holding JSON into out. An empty envelope leaves out untouched.
func (b *Box) OpenJSON(envelope string, out any) error {
	if envelope == "" {
		return nil
	}
	pt, err := b.Open(envelope)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(pt), out)
}
