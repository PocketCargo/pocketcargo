// Package secretcodec provides a small AES-GCM codec for at-rest encryption
// of opaque secret strings in the database. Ciphertext is prefixed with
// `enc:v1:` so decryption is a no-op on plaintext values, which lets callers
// roll out encryption gracefully and migrate older rows in place.
//
// The same instance encrypts host SSH passwords (via the pbstore repository)
// and version_envs.env_value when is_secret=true (via the API handlers).
// All use the master key from POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY,
// hashed to 32 bytes via SHA-256.
package secretcodec

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Prefix marks a value as having been encrypted by this codec.
const Prefix = "enc:v1:"

// ErrKeyNotConfigured is returned by Encrypt/Decrypt when the codec was
// constructed with an empty key but the caller still asks for crypto.
var ErrKeyNotConfigured = errors.New("secretcodec: encryption key is not configured")

// Codec is safe for concurrent use; it holds an immutable hashed key.
type Codec struct {
	key []byte
}

// New returns a Codec whose key is SHA-256(rawKey). If rawKey is empty, the
// returned codec rejects encryption with ErrKeyNotConfigured and passes
// through unprefixed values on decrypt (useful for dev / pre-encryption data).
func New(rawKey string) *Codec {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return &Codec{key: nil}
	}
	sum := sha256.Sum256([]byte(trimmed))
	return &Codec{key: sum[:]}
}

// Encrypt seals plaintext into a Prefix-marked base64 blob. Empty input
// returns "" (no encryption performed) so callers can pass through "unset".
func (c *Codec) Encrypt(plaintext string) (string, error) {
	if strings.TrimSpace(plaintext) == "" {
		return "", nil
	}
	if len(c.key) == 0 {
		return "", ErrKeyNotConfigured
	}

	block, err := aes.NewCipher(c.key)
	if err != nil {
		return "", fmt.Errorf("create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create gcm: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("read nonce: %w", err)
	}

	ciphertext := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	payload := append(nonce, ciphertext...)
	return Prefix + base64.StdEncoding.EncodeToString(payload), nil
}

// Decrypt is the inverse of Encrypt. Values without Prefix are returned
// unchanged so the column can hold mixed plaintext/ciphertext during a
// migration window. Empty input returns "".
func (c *Codec) Decrypt(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, Prefix) {
		return value, nil
	}
	if len(c.key) == 0 {
		return "", ErrKeyNotConfigured
	}

	raw := strings.TrimPrefix(value, Prefix)
	payload, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("decode payload: %w", err)
	}

	block, err := aes.NewCipher(c.key)
	if err != nil {
		return "", fmt.Errorf("create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create gcm: %w", err)
	}

	nonceSize := gcm.NonceSize()
	if len(payload) < nonceSize {
		return "", errors.New("invalid encrypted payload")
	}
	nonce := payload[:nonceSize]
	ciphertext := payload[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(plaintext), nil
}
