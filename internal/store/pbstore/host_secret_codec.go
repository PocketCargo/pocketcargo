package pbstore

import (
	"errors"

	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// hostSecretCodec wraps the shared secretcodec.Codec so the pbstore call
// sites keep their original Encrypt/DecryptOptional names. The actual AES-GCM
// implementation lives in internal/secretcodec.
//
// Host secrets use purpose-specific keys and fixed field bindings; existing
// enc:v1 rows remain readable through the legacy key fallback.
const (
	hostSecretPurpose   = "host"
	hostSSHPasswordBind = "hosts.ssh_password"
	hostSSHKeyBind      = "hosts.ssh_key"
)

// ErrHostSecretKeyNotConfigured is returned when the codec was built without
// a key but a caller asks for crypto.
var ErrHostSecretKeyNotConfigured = secretcodec.ErrKeyNotConfigured

type hostSecretCodec struct {
	inner *secretcodec.Codec
}

func newHostSecretCodec(rawKey string) *hostSecretCodec {
	if rawKey == "" {
		return &hostSecretCodec{inner: secretcodec.FromEnvironment()}
	}
	return &hostSecretCodec{inner: secretcodec.New(rawKey)}
}

func (c *hostSecretCodec) EncryptOptional(plaintext string) (string, error) {
	if c == nil || c.inner == nil {
		return "", errors.New("hostSecretCodec is nil")
	}
	return c.inner.EncryptFor(hostSecretPurpose, hostSSHPasswordBind, plaintext)
}

func (c *hostSecretCodec) DecryptOptional(value string) (string, error) {
	if c == nil || c.inner == nil {
		return "", errors.New("hostSecretCodec is nil")
	}
	return c.inner.DecryptFor(hostSecretPurpose, hostSSHPasswordBind, value)
}

func (c *hostSecretCodec) EncryptSSHKey(plaintext string) (string, error) {
	if c == nil || c.inner == nil {
		return "", errors.New("hostSecretCodec is nil")
	}
	return c.inner.EncryptFor(hostSecretPurpose, hostSSHKeyBind, plaintext)
}

func (c *hostSecretCodec) DecryptSSHKey(value string) (string, error) {
	if c == nil || c.inner == nil {
		return "", errors.New("hostSecretCodec is nil")
	}
	return c.inner.DecryptFor(hostSecretPurpose, hostSSHKeyBind, value)
}
