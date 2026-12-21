package secretcodec

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"strings"
	"testing"
)

func testMasterKey(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envMasterKey, base64.StdEncoding.EncodeToString(raw))
	t.Setenv(envMasterKeyFile, "")
	t.Setenv(envMasterKeyPrevious, "")
	t.Setenv(envLegacyKey, "")
	return base64.StdEncoding.EncodeToString(raw)
}

func TestV2RoundTripAndBinding(t *testing.T) {
	testMasterKey(t)
	codec := FromEnvironment()
	ciphertext, err := codec.EncryptFor("settings", "dns.cloudflare_token", "super-secret")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(ciphertext, PrefixV2) {
		t.Fatalf("expected v2 prefix, got %q", ciphertext)
	}
	if strings.Contains(ciphertext, "super-secret") {
		t.Fatal("ciphertext leaked plaintext")
	}
	plain, err := codec.DecryptFor("settings", "dns.cloudflare_token", ciphertext)
	if err != nil || plain != "super-secret" {
		t.Fatalf("decrypt: %q, %v", plain, err)
	}
	if _, err := codec.DecryptFor("settings", "backup.hmac_secret", ciphertext); err == nil {
		t.Fatal("ciphertext decrypted with a different binding")
	}
	if _, err := codec.DecryptFor("host", "dns.cloudflare_token", ciphertext); err == nil {
		t.Fatal("ciphertext decrypted with a different purpose")
	}
}

func TestLegacyV1Decryption(t *testing.T) {
	legacy := "legacy-test-key-material"
	t.Setenv(envMasterKey, "")
	t.Setenv(envMasterKeyFile, "")
	t.Setenv(envMasterKeyPrevious, "")
	t.Setenv(envLegacyKey, legacy)

	key := sha256.Sum256([]byte(legacy))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatal(err)
	}
	payload := append(nonce, gcm.Seal(nil, nonce, []byte("legacy-secret"), nil)...)
	v1 := Prefix + base64.StdEncoding.EncodeToString(payload)

	codec := FromEnvironment()
	plain, err := codec.DecryptFor("host", "hosts.ssh_password", v1)
	if err != nil || plain != "legacy-secret" {
		t.Fatalf("legacy decrypt: %q, %v", plain, err)
	}
}

func TestReencryptForUsesCurrentKey(t *testing.T) {
	firstKey := make([]byte, 32)
	secondKey := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, firstKey); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(rand.Reader, secondKey); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envMasterKey, hex.EncodeToString(firstKey))
	t.Setenv(envMasterKeyFile, "")
	t.Setenv(envMasterKeyPrevious, "")
	t.Setenv(envLegacyKey, "")
	oldCodec := FromEnvironment()
	oldCT, err := oldCodec.EncryptFor("settings", "backup.hmac_secret", "rotated-value")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(envMasterKey, hex.EncodeToString(secondKey))
	t.Setenv(envMasterKeyPrevious, hex.EncodeToString(firstKey))
	newCodec := FromEnvironment()
	if upgraded, changed, err := newCodec.ReencryptFor("settings", "backup.hmac_secret", oldCT); err != nil || !changed || upgraded == oldCT {
		t.Fatalf("reencrypt previous-key ciphertext: changed=%v err=%v", changed, err)
	} else {
		if plain, err := newCodec.DecryptFor("settings", "backup.hmac_secret", upgraded); err != nil || plain != "rotated-value" {
			t.Fatalf("decrypt reencrypted value: %q, %v", plain, err)
		}
		if again, changed, err := newCodec.ReencryptFor("settings", "backup.hmac_secret", upgraded); err != nil || changed || again != upgraded {
			t.Fatalf("current-key ciphertext should be unchanged: changed=%v err=%v", changed, err)
		}
		t.Setenv(envMasterKeyPrevious, "")
		withoutPrevious := FromEnvironment()
		if plain, err := withoutPrevious.DecryptFor("settings", "backup.hmac_secret", upgraded); err != nil || plain != "rotated-value" {
			t.Fatalf("decrypt reencrypted value without previous key: %q, %v", plain, err)
		}
	}
}

func TestReencryptForUpgradesLegacyV1(t *testing.T) {
	legacy := "legacy-key-for-reencrypt"
	testMasterKey(t)
	t.Setenv(envLegacyKey, legacy)
	legacyRoot := sha256.Sum256([]byte(legacy))
	block, err := aes.NewCipher(legacyRoot[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatal(err)
	}
	old := Prefix + base64.StdEncoding.EncodeToString(append(nonce, gcm.Seal(nil, nonce, []byte("legacy-value"), nil)...))

	codec := FromEnvironment()
	upgraded, changed, err := codec.ReencryptFor("host", "hosts.ssh_key", old)
	if err != nil || !changed || !strings.HasPrefix(upgraded, PrefixV2) {
		t.Fatalf("upgrade legacy ciphertext: changed=%v err=%v", changed, err)
	}
	if plain, err := codec.DecryptFor("host", "hosts.ssh_key", upgraded); err != nil || plain != "legacy-value" {
		t.Fatalf("decrypt upgraded value: %q, %v", plain, err)
	}
}

func TestKeyIDRotationAndWrongKey(t *testing.T) {
	firstKey := make([]byte, 32)
	secondKey := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, firstKey); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(rand.Reader, secondKey); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envMasterKey, hex.EncodeToString(firstKey))
	t.Setenv(envMasterKeyFile, "")
	t.Setenv(envMasterKeyPrevious, "")
	t.Setenv(envLegacyKey, "")
	oldCodec := FromEnvironment()
	oldCT, err := oldCodec.EncryptFor("settings", "key", "value")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(envMasterKey, hex.EncodeToString(secondKey))
	t.Setenv(envMasterKeyPrevious, hex.EncodeToString(firstKey))
	newCodec := FromEnvironment()
	if plain, err := newCodec.DecryptFor("settings", "key", oldCT); err != nil || plain != "value" {
		t.Fatalf("decrypt previous key ciphertext: %q, %v", plain, err)
	}
	newCT, err := newCodec.EncryptFor("settings", "key", "value")
	if err != nil || newCT == oldCT {
		t.Fatalf("new encryption did not use active key: %q, %v", newCT, err)
	}
	if strings.Split(strings.TrimPrefix(newCT, PrefixV2), ":")[0] == strings.Split(strings.TrimPrefix(oldCT, PrefixV2), ":")[0] {
		t.Fatal("new ciphertext reused old key id")
	}

	t.Setenv(envMasterKeyPrevious, "")
	rotated := FromEnvironment()
	if _, err := rotated.DecryptFor("settings", "key", oldCT); err == nil {
		t.Fatal("old ciphertext decrypted after previous key removal")
	}
}
