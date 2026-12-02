package pbstore

import (
	"errors"

	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// hostSecretCodec wraps the shared secretcodec.Codec so the pbstore call
// sites keep their original Encrypt/DecryptOptional names. The actual AES-GCM
// implementation lives in internal/secretcodec and is also used by the env
// upsert/list handlers to protect version_envs.env_value when is_secret=true.

const hostSecretPrefix = secretcodec.Prefix

// ErrHostSecretKeyNotConfigured is returned when the codec was built without
// a key but a caller asks for crypto. Aliases the package error so existing
// `errors.Is` checks keep working.
var ErrHostSecretKeyNotConfigured = secretcodec.ErrKeyNotConfigured

type hostSecretCodec struct {
	inner *secretcodec.Codec
}

func newHostSecretCodec(rawKey string) *hostSecretCodec {
	return &hostSecretCodec{inner: secretcodec.New(rawKey)}
}

func (c *hostSecretCodec) EncryptOptional(plaintext string) (string, error) {
	if c == nil || c.inner == nil {
		return "", errors.New("hostSecretCodec is nil")
	}
	return c.inner.Encrypt(plaintext)
}

func (c *hostSecretCodec) DecryptOptional(value string) (string, error) {
	if c == nil || c.inner == nil {
		return "", errors.New("hostSecretCodec is nil")
	}
	return c.inner.Decrypt(value)
}
