package authn

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// SecretBox encrypts small secrets (TOTP shared secrets) before they reach the database, so a database
// leak alone does not hand out second factors. AES-256-GCM with a random nonce per value.
type SecretBox struct {
	aead cipher.AEAD
}

// ErrSealed is returned when a stored value cannot be decrypted (wrong key or tampering).
var ErrSealed = errors.New("sealed value cannot be opened")

// NewSecretBox derives the AES key from key (at least 32 bytes of secret material).
func NewSecretBox(key string) (*SecretBox, error) {
	if len(key) < 32 {
		return nil, errors.New("secret box key must be at least 32 bytes")
	}
	sum := sha256.Sum256([]byte("hr-api/secretbox/v1\x00" + key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, fmt.Errorf("secret box cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret box gcm: %w", err)
	}
	return &SecretBox{aead: aead}, nil
}

// Seal returns base64(nonce || ciphertext).
func (b *SecretBox) Seal(plain string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("secret box nonce: %w", err)
	}
	out := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return base64.RawStdEncoding.EncodeToString(out), nil
}

// Open reverses Seal.
func (b *SecretBox) Open(sealed string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", ErrSealed
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", ErrSealed
	}
	return string(plain), nil
}
