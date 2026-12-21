package pbstore

import (
	"fmt"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// MigrateStoredSecrets upgrades legacy plaintext/v1 columns to v2 ciphertext
// and re-encrypts v2 ciphertexts that were written with a previous master key.
// It is idempotent: values already using the active key are left untouched.
func MigrateStoredSecrets(app core.App) (hosts int, envs int, settingsCount int, domains int, err error) {
	if app == nil {
		return 0, 0, 0, 0, nil
	}
	codec := secretcodec.FromEnvironment()

	hostRecords := []*core.Record{}
	if err := app.RecordQuery("hosts").All(&hostRecords); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("load hosts for secret migration: %w", err)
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
			if raw == "" {
				continue
			}
			if strings.HasPrefix(raw, secretcodec.PrefixV2) {
				upgraded, reencrypted, upgradeErr := codec.ReencryptFor(hostSecretPurpose, item.binding, raw)
				if upgradeErr != nil {
					return hosts, envs, settingsCount, domains, fmt.Errorf("re-encrypt %s for host %s: %w", item.field, record.Id, upgradeErr)
				}
				if reencrypted {
					record.Set(item.field, upgraded)
					changed = true
				}
				continue
			}
			plaintext := raw
			if strings.HasPrefix(raw, secretcodec.Prefix) {
				decrypted, decryptErr := codec.DecryptFor(hostSecretPurpose, item.binding, raw)
				if decryptErr != nil {
					return hosts, envs, settingsCount, domains, fmt.Errorf("decrypt legacy %s for host %s: %w", item.field, record.Id, decryptErr)
				}
				plaintext = decrypted
			}
			encrypted, encryptErr := codec.EncryptFor(hostSecretPurpose, item.binding, plaintext)
			if encryptErr != nil {
				return hosts, envs, settingsCount, domains, fmt.Errorf("encrypt %s for host %s: %w", item.field, record.Id, encryptErr)
			}
			record.Set(item.field, encrypted)
			changed = true
		}
		if changed {
			if err := app.Save(record); err != nil {
				return hosts, envs, settingsCount, domains, fmt.Errorf("save migrated host %s: %w", record.Id, err)
			}
			hosts++
		}
	}

	envRecords := []*core.Record{}
	if err := app.RecordQuery("version_envs").All(&envRecords); err != nil {
		return hosts, envs, settingsCount, domains, fmt.Errorf("load version envs for secret migration: %w", err)
	}
	for _, record := range envRecords {
		if record == nil || !record.GetBool("is_secret") {
			continue
		}
		raw := record.GetString("env_value")
		if raw == "" {
			continue
		}
		if strings.HasPrefix(raw, secretcodec.PrefixV2) {
			upgraded, reencrypted, upgradeErr := codec.ReencryptFor("version-env", "version_envs", raw)
			if upgradeErr != nil {
				return hosts, envs, settingsCount, domains, fmt.Errorf("re-encrypt env %s: %w", record.GetString("env_key"), upgradeErr)
			}
			if reencrypted {
				record.Set("env_value", upgraded)
				if err := app.Save(record); err != nil {
					return hosts, envs, settingsCount, domains, fmt.Errorf("save migrated env %s: %w", record.GetString("env_key"), err)
				}
				envs++
			}
			continue
		}
		plaintext := raw
		if strings.HasPrefix(raw, secretcodec.Prefix) {
			decrypted, decryptErr := codec.DecryptFor("version-env", "version_envs", raw)
			if decryptErr != nil {
				return hosts, envs, settingsCount, domains, fmt.Errorf("decrypt legacy env %s: %w", record.GetString("env_key"), decryptErr)
			}
			plaintext = decrypted
		}
		encrypted, encryptErr := codec.EncryptFor("version-env", "version_envs", plaintext)
		if encryptErr != nil {
			return hosts, envs, settingsCount, domains, fmt.Errorf("encrypt env %s: %w", record.GetString("env_key"), encryptErr)
		}
		record.Set("env_value", encrypted)
		if err := app.Save(record); err != nil {
			return hosts, envs, settingsCount, domains, fmt.Errorf("save migrated env %s: %w", record.GetString("env_key"), err)
		}
		envs++
	}

	settingsRecords := []*core.Record{}
	if err := app.RecordQuery("app_settings").All(&settingsRecords); err != nil {
		return hosts, envs, settingsCount, domains, fmt.Errorf("load settings for secret migration: %w", err)
	}
	for _, record := range settingsRecords {
		if record == nil {
			continue
		}
		raw := record.GetString("secret_value")
		key := strings.TrimSpace(record.GetString("key"))
		if raw == "" || key == "" {
			continue
		}
		upgraded, changed, upgradeErr := codec.ReencryptFor("settings", key, raw)
		if upgradeErr != nil {
			return hosts, envs, settingsCount, domains, fmt.Errorf("re-encrypt setting %s: %w", key, upgradeErr)
		}
		if !changed {
			continue
		}
		record.Set("secret_value", upgraded)
		if err := app.Save(record); err != nil {
			return hosts, envs, settingsCount, domains, fmt.Errorf("save migrated setting %s: %w", key, err)
		}
		settingsCount++
	}

	instanceRecords := []*core.Record{}
	if err := app.RecordQuery("instances").All(&instanceRecords); err != nil {
		return hosts, envs, settingsCount, domains, fmt.Errorf("load instances for secret migration: %w", err)
	}
	for _, record := range instanceRecords {
		if record == nil {
			continue
		}
		raw := record.GetString("domain_tls_key")
		if raw == "" {
			continue
		}
		upgraded, changed, upgradeErr := codec.ReencryptFor("instance-domain", "instances.domain_tls_key", raw)
		if upgradeErr != nil {
			return hosts, envs, settingsCount, domains, fmt.Errorf("re-encrypt domain TLS key for instance %s: %w", record.Id, upgradeErr)
		}
		if !changed {
			continue
		}
		record.Set("domain_tls_key", upgraded)
		if err := app.Save(record); err != nil {
			return hosts, envs, settingsCount, domains, fmt.Errorf("save migrated domain TLS key for instance %s: %w", record.Id, err)
		}
		domains++
	}

	return hosts, envs, settingsCount, domains, nil
}
