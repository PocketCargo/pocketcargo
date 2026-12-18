package pbstore

import (
	"fmt"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// MigrateStoredSecrets upgrades legacy plaintext/v1 columns to v2 ciphertext.
// It is idempotent: values already using enc:v2 are left untouched.
func MigrateStoredSecrets(app core.App) (hosts int, envs int, err error) {
	if app == nil {
		return 0, 0, nil
	}
	codec := secretcodec.FromEnvironment()

	hostRecords := []*core.Record{}
	if err := app.RecordQuery("hosts").All(&hostRecords); err != nil {
		return 0, 0, fmt.Errorf("load hosts for secret migration: %w", err)
	}
	for _, record := range hostRecords {
		if record == nil {
			continue
		}
		changed := false
		for _, item := range []struct {
			field   string
			binding string
		}{
			{"ssh_password", hostSSHPasswordBind},
			{"ssh_key", hostSSHKeyBind},
		} {
			raw := record.GetString(item.field)
			if raw == "" || strings.HasPrefix(raw, secretcodec.PrefixV2) {
				continue
			}
			plaintext := raw
			if strings.HasPrefix(raw, secretcodec.Prefix) {
				decrypted, decryptErr := codec.DecryptFor(hostSecretPurpose, item.binding, raw)
				if decryptErr != nil {
					return hosts, envs, fmt.Errorf("decrypt legacy %s for host %s: %w", item.field, record.Id, decryptErr)
				}
				plaintext = decrypted
			}
			encrypted, encryptErr := codec.EncryptFor(hostSecretPurpose, item.binding, plaintext)
			if encryptErr != nil {
				return hosts, envs, fmt.Errorf("encrypt %s for host %s: %w", item.field, record.Id, encryptErr)
			}
			record.Set(item.field, encrypted)
			changed = true
		}
		if changed {
			if err := app.Save(record); err != nil {
				return hosts, envs, fmt.Errorf("save migrated host %s: %w", record.Id, err)
			}
			hosts++
		}
	}

	envRecords := []*core.Record{}
	if err := app.RecordQuery("version_envs").All(&envRecords); err != nil {
		return hosts, envs, fmt.Errorf("load version envs for secret migration: %w", err)
	}
	for _, record := range envRecords {
		if record == nil || !record.GetBool("is_secret") {
			continue
		}
		raw := record.GetString("env_value")
		if raw == "" || strings.HasPrefix(raw, secretcodec.PrefixV2) {
			continue
		}
		plaintext := raw
		if strings.HasPrefix(raw, secretcodec.Prefix) {
			decrypted, decryptErr := codec.DecryptFor("version-env", "version_envs", raw)
			if decryptErr != nil {
				return hosts, envs, fmt.Errorf("decrypt legacy env %s: %w", record.GetString("env_key"), decryptErr)
			}
			plaintext = decrypted
		}
		encrypted, encryptErr := codec.EncryptFor("version-env", "version_envs", plaintext)
		if encryptErr != nil {
			return hosts, envs, fmt.Errorf("encrypt env %s: %w", record.GetString("env_key"), encryptErr)
		}
		record.Set("env_value", encrypted)
		if err := app.Save(record); err != nil {
			return hosts, envs, fmt.Errorf("save migrated env %s: %w", record.GetString("env_key"), err)
		}
		envs++
	}
	return hosts, envs, nil
}
