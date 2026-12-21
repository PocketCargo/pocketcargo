// Package secretcodec provides AES-GCM encryption for opaque secret strings
// stored in the control-plane database.
//
// New ciphertexts use the v2 format:
//
//	enc:v2:<key-id>:<base64(nonce || ciphertext || tag)>
//
// The encryption key for each value is derived from the installation master
// key with HKDF-SHA256 using a purpose and binding string. Binding context is
// also authenticated as AES-GCM additional data, so ciphertext cannot be
// silently moved between fields or settings. Existing enc:v1 values remain
// readable with the legacy POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY.
//
// The master key is supplied outside the database through
// POCKETCARGO_MASTER_KEY, POCKETCARGO_MASTER_KEY_FILE, or (for backward
// compatibility) POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY.
package secretcodec

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/hkdf"
)

// Prefix is the legacy v1 ciphertext prefix.
const Prefix = "enc:v1:"

// PrefixV2 marks values encrypted with the purpose-derived v2 format.
const PrefixV2 = "enc:v2:"

// ErrKeyNotConfigured is returned by Encrypt/Decrypt when the codec was
// constructed without a key but the caller still asks for crypto.
var ErrKeyNotConfigured = errors.New("secretcodec: encryption key is not configured")

const (
	envMasterKey         = "POCKETCARGO_MASTER_KEY"
	envMasterKeyFile     = "POCKETCARGO_MASTER_KEY_FILE"
	envMasterKeyPrevious = "POCKETCARGO_MASTER_KEY_PREVIOUS"
	envLegacyKey         = "POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"
	defaultPurpose       = "default"
	v2HKDFSalt           = "pocketcargo/v2"
)

type keyEntry struct {
	id  string
	key []byte
}

// Codec is safe for concurrent use; it holds immutable key material.
type Codec struct {
	current  keyEntry
	previous []keyEntry
	legacy   []byte
	initErr  error
}

// New returns a Codec built from the legacy raw-key contract: the AES key is
// SHA-256(rawKey). It is kept for unit tests and embedded callers that do not
// use the environment-backed master key.
func New(rawKey string) *Codec {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return &Codec{}
	}
	root := sha256.Sum256([]byte(trimmed))
	return &Codec{
		current: keyEntry{id: keyID(root[:]), key: append([]byte(nil), root[:]...)},
		legacy:  append([]byte(nil), root[:]...),
	}
}

// FromEnvironment builds a Codec from the process environment and optional
// master key file. It never generates a key.
func FromEnvironment() *Codec {
	c := &Codec{}
	legacyRaw := strings.TrimSpace(os.Getenv(envLegacyKey))
	legacySet := legacyRaw != ""

	material, sourceSet, err := loadMasterMaterial()
	if err != nil {
		c.initErr = err
		// Keep legacy material available so existing rows can still be read
		// when the configured key file is temporarily unreadable.
		if legacySet {
			root := sha256.Sum256([]byte(legacyRaw))
			c.legacy = append([]byte(nil), root[:]...)
		}
		return c
	}
	if !sourceSet {
		if !legacySet {
			return c
		}
		root := sha256.Sum256([]byte(legacyRaw))
		c.current = keyEntry{id: keyID(root[:]), key: append([]byte(nil), root[:]...)}
		// Legacy ciphertext used the same SHA-256 key.
		c.legacy = append([]byte(nil), root[:]...)
		return c
	}

	root := parseMasterMaterial(material)
	c.current = keyEntry{id: keyID(root), key: root}
	if legacySet {
		legacyRoot := sha256.Sum256([]byte(legacyRaw))
		c.legacy = append([]byte(nil), legacyRoot[:]...)
	}
	for _, raw := range loadPreviousMaterials() {
		prev := parseMasterMaterial(raw)
		entry := keyEntry{id: keyID(prev), key: prev}
		if entry.id == c.current.id {
			continue
		}
		c.previous = append(c.previous, entry)
	}
	return c
}

// MasterKeyConfigured reports whether any master/legacy key material is
// available to the process.
func MasterKeyConfigured() bool {
	if strings.TrimSpace(os.Getenv(envMasterKey)) != "" {
		return true
	}
	if path := strings.TrimSpace(os.Getenv(envMasterKeyFile)); path != "" {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return true
		}
	}
	return strings.TrimSpace(os.Getenv(envLegacyKey)) != ""
}

func loadMasterMaterial() (string, bool, error) {
	if raw := strings.TrimSpace(os.Getenv(envMasterKey)); raw != "" {
		return raw, true, nil
	}
	path := strings.TrimSpace(os.Getenv(envMasterKeyFile))
	if path == "" {
		return "", false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", true, fmt.Errorf("read %s: %w", envMasterKeyFile, err)
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", true, fmt.Errorf("%s is empty", envMasterKeyFile)
	}
	return value, true, nil
}

func loadPreviousMaterials() []string {
	raw := strings.TrimSpace(os.Getenv(envMasterKeyPrevious))
	if raw == "" {
		return nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if value := strings.TrimSpace(field); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func parseMasterMaterial(raw string) []byte {
	trimmed := strings.TrimSpace(raw)
	if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == 32 {
		return decoded
	}
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decoded) == 32 {
		return decoded
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(decoded) == 32 {
		return decoded
	}
	// Arbitrary secret strings (including legacy keys) are accepted so
	// existing deployments keep working; callers should prefer 32 random bytes.
	sum := sha256.Sum256([]byte(trimmed))
	return append([]byte(nil), sum[:]...)
}

func keyID(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:6])
}

func deriveKey(root []byte, purpose, binding string) []byte {
	info := purpose + ":" + binding
	reader := hkdf.New(sha256.New, root, []byte(v2HKDFSalt), []byte(info))
	key := make([]byte, 32)
	if _, err := io.ReadFull(reader, key); err != nil {
		panic("secretcodec: derive key: " + err.Error())
	}
	return key
}

func aad(purpose, binding string) []byte {
	return []byte("pocketcargo:v2:" + purpose + ":" + binding)
}

// Encrypt encrypts using the default purpose. New callers should use
// EncryptFor with an explicit purpose and binding.
func (c *Codec) Encrypt(plaintext string) (string, error) {
	return c.EncryptFor(defaultPurpose, "", plaintext)
}

// Decrypt decrypts a default-purpose v2 value or a legacy v1 value.
func (c *Codec) Decrypt(value string) (string, error) {
	return c.DecryptFor(defaultPurpose, "", value)
}

// EncryptFor encrypts plaintext with a key derived from the master key for
// the given purpose and binding (for example "settings" and a setting key).
// Empty input returns "" without performing encryption.
func (c *Codec) EncryptFor(purpose, binding, plaintext string) (string, error) {
	if strings.TrimSpace(plaintext) == "" {
		return "", nil
	}
	if c == nil || len(c.current.key) == 0 {
		if c != nil && c.initErr != nil {
			return "", c.initErr
		}
		return "", ErrKeyNotConfigured
	}

	key := deriveKey(c.current.key, purpose, binding)
	block, err := aes.NewCipher(key)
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

	ciphertext := gcm.Seal(nil, nonce, []byte(plaintext), aad(purpose, binding))
	payload := append(nonce, ciphertext...)
	return PrefixV2 + c.current.id + ":" + base64.StdEncoding.EncodeToString(payload), nil
}

// ReencryptFor rewrites a legacy v1 or previous-key v2 ciphertext using the
// current master key. It returns the original value and changed=false when the
// value is empty, plaintext, or already encrypted with the current key. It is
// used for online master-key rotation after POCKETCARGO_MASTER_KEY_PREVIOUS is
// configured.
func (c *Codec) ReencryptFor(purpose, binding, value string) (string, bool, error) {
	if strings.TrimSpace(value) == "" {
		return value, false, nil
	}
	if !strings.HasPrefix(value, Prefix) && !strings.HasPrefix(value, PrefixV2) {
		return value, false, nil
	}
	if strings.HasPrefix(value, PrefixV2) {
		parts := strings.SplitN(strings.TrimPrefix(value, PrefixV2), ":", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return "", false, errors.New("invalid v2 encrypted payload")
		}
		if c != nil && parts[0] == c.current.id && len(c.current.key) > 0 {
			return value, false, nil
		}
	}
	if c == nil || len(c.current.key) == 0 {
		if c != nil && c.initErr != nil {
			return "", false, c.initErr
		}
		return "", false, ErrKeyNotConfigured
	}
	plaintext, err := c.DecryptFor(purpose, binding, value)
	if err != nil {
		return "", false, err
	}
	encrypted, err := c.EncryptFor(purpose, binding, plaintext)
	if err != nil {
		return "", false, err
	}
	return encrypted, encrypted != value, nil
}

// DecryptFor decrypts a v2 value produced for the same purpose and binding.
// Legacy v1 values are decrypted with the legacy key. Values without a known
// prefix are returned unchanged so plaintext legacy columns remain readable.
func (c *Codec) DecryptFor(purpose, binding, value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	if strings.HasPrefix(value, Prefix) {
		return c.decryptLegacy(value)
	}
	if strings.HasPrefix(value, PrefixV2) {
		return c.decryptV2(purpose, binding, value)
	}
	return value, nil
}

func (c *Codec) decryptLegacy(value string) (string, error) {
	if c == nil || len(c.legacy) == 0 {
		if c != nil && c.initErr != nil {
			return "", c.initErr
		}
		return "", ErrKeyNotConfigured
	}
	raw := strings.TrimPrefix(value, Prefix)
	payload, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("decode payload: %w", err)
	}
	block, err := aes.NewCipher(c.legacy)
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
	plaintext, err := gcm.Open(nil, payload[:nonceSize], payload[nonceSize:], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(plaintext), nil
}

func (c *Codec) decryptV2(purpose, binding, value string) (string, error) {
	if c == nil {
		return "", ErrKeyNotConfigured
	}
	parts := strings.SplitN(strings.TrimPrefix(value, PrefixV2), ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("invalid v2 encrypted payload")
	}
	entry, ok := c.findKey(parts[0])
	if !ok {
		if c.initErr != nil {
			return "", c.initErr
		}
		return "", fmt.Errorf("encryption key %q is not configured", parts[0])
	}
	payload, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode payload: %w", err)
	}
	key := deriveKey(entry.key, purpose, binding)
	block, err := aes.NewCipher(key)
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
	plaintext, err := gcm.Open(nil, payload[:nonceSize], payload[nonceSize:], aad(purpose, binding))
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(plaintext), nil
}

func (c *Codec) findKey(id string) (keyEntry, bool) {
	if c == nil {
		return keyEntry{}, false
	}
	if c.current.id == id && len(c.current.key) > 0 {
		return c.current, true
	}
	for _, entry := range c.previous {
		if entry.id == id && len(entry.key) > 0 {
			return entry, true
		}
	}
	return keyEntry{}, false
}
