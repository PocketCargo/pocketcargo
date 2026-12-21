package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

type settingsConfigItem struct {
	Key        string   `json:"key"`
	Group      string   `json:"group"`
	Label      string   `json:"label"`
	Kind       string   `json:"kind"`
	Secret     bool     `json:"secret"`
	Value      string   `json:"value"`
	Configured bool     `json:"configured"`
	Source     string   `json:"source"`
	Options    []string `json:"options"`
}

type settingsConfigResponse struct {
	Groups []struct {
		Key   string `json:"key"`
		Label string `json:"label"`
	} `json:"groups"`
	Items []settingsConfigItem `json:"items"`
}

func findSettingItem(t *testing.T, items []settingsConfigItem, key string) settingsConfigItem {
	t.Helper()
	for _, item := range items {
		if item.Key == key {
			return item
		}
	}
	t.Fatalf("setting %s not found in response", key)
	return settingsConfigItem{}
}

func TestSettingsConfigEncryptsSecretsAndRedactsAPI(t *testing.T) {
	const legacyHMAC = "legacy-hmac-secret-for-import-test"
	const doToken = "do-token-plaintext-value"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", legacyHMAC)
	t.Setenv("POCKETCARGO_DIGITALOCEAN_TOKEN", "")
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_SECRET_KEY", "")
	base, shutdown := startTestApp(t)
	defer shutdown()

	doJSONAuth(t, http.MethodGet, base+"/api/settings/config", "", nil, http.StatusUnauthorized, nil)

	user := registerAndLogin(t, base, "settings-config")

	var initial settingsConfigResponse
	doJSONAuth(t, http.MethodGet, base+"/api/settings/config", user.Token, nil, http.StatusOK, &initial)
	if len(initial.Groups) == 0 || len(initial.Items) == 0 {
		t.Fatal("expected settings groups and items")
	}

	hmacItem := findSettingItem(t, initial.Items, settings.KeyBackupHMACSecret)
	if !hmacItem.Secret || !hmacItem.Configured || hmacItem.Value != "" {
		t.Fatalf("imported HMAC secret should be configured, secret, and redacted: %+v", hmacItem)
	}
	if hmacItem.Source != settings.SourceDatabase {
		t.Fatalf("expected legacy env value to be imported into database, source=%q", hmacItem.Source)
	}
	if settings.Get(settings.KeyBackupHMACSecret) != legacyHMAC {
		t.Fatal("imported HMAC secret did not resolve to the legacy value")
	}

	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	var hmacRows []*pbcore.Record
	if err := app.RecordQuery(settings.Collection).AndWhere(dbx.HashExp{"key": settings.KeyBackupHMACSecret}).All(&hmacRows); err != nil || len(hmacRows) != 1 {
		t.Fatalf("load imported hmac row: len=%d err=%v", len(hmacRows), err)
	}
	if ciphertext := hmacRows[0].GetString("secret_value"); ciphertext == "" || strings.Contains(ciphertext, legacyHMAC) || !strings.HasPrefix(ciphertext, "enc:v2:") {
		t.Fatal("imported HMAC secret was not stored as v2 ciphertext")
	}
	if hmacRows[0].GetString("value") != "" || !hmacRows[0].GetBool("is_secret") {
		t.Fatal("secret row stored plaintext value or missing is_secret")
	}

	var updated settingsConfigResponse
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"values": map[string]string{
			settings.KeyProviderDigitalOceanToken: doToken,
			settings.KeyBackupStorageBucket:       "fixture-bucket",
		},
	}, http.StatusOK, &updated)
	tokenItem := findSettingItem(t, updated.Items, settings.KeyProviderDigitalOceanToken)
	if !tokenItem.Configured || tokenItem.Value != "" {
		t.Fatalf("provider token should be configured and redacted: %+v", tokenItem)
	}
	bucketItem := findSettingItem(t, updated.Items, settings.KeyBackupStorageBucket)
	if bucketItem.Value != "fixture-bucket" || bucketItem.Source != settings.SourceDatabase {
		t.Fatalf("bucket setting not returned: %+v", bucketItem)
	}
	if settings.ProviderToken("digitalocean") != doToken {
		t.Fatal("runtime provider token did not resolve from the database")
	}

	var tokenRows []*pbcore.Record
	if err := app.RecordQuery(settings.Collection).AndWhere(dbx.HashExp{"key": settings.KeyProviderDigitalOceanToken}).All(&tokenRows); err != nil || len(tokenRows) != 1 {
		t.Fatalf("load provider token row: len=%d err=%v", len(tokenRows), err)
	}
	firstCiphertext := tokenRows[0].GetString("secret_value")
	if firstCiphertext == "" || strings.Contains(firstCiphertext, doToken) || !strings.HasPrefix(firstCiphertext, "enc:v2:") {
		t.Fatal("provider token was not encrypted at rest")
	}

	// Unrelated updates must preserve the existing secret and ciphertext.
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"values": map[string]string{settings.KeyBackupStorageBucket: "second-bucket"},
	}, http.StatusOK, &updated)
	if item := findSettingItem(t, updated.Items, settings.KeyProviderDigitalOceanToken); !item.Configured {
		t.Fatal("unrelated update cleared provider token")
	}
	if err := app.RecordQuery(settings.Collection).AndWhere(dbx.HashExp{"key": settings.KeyProviderDigitalOceanToken}).All(&tokenRows); err != nil || len(tokenRows) != 1 {
		t.Fatal("reload provider token row failed")
	}
	if tokenRows[0].GetString("secret_value") != firstCiphertext {
		t.Fatal("unrelated update re-encrypted or replaced provider token")
	}

	// The API response must never contain the stored secret plaintext.
	req, err := http.NewRequest(http.MethodGet, base+"/api/settings/config", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", user.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(raw), doToken) || strings.Contains(string(raw), legacyHMAC) {
		t.Fatal("settings API response leaked secret plaintext")
	}

	// Validation failures.
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"values": map[string]string{settings.KeyDNSMode: "bogus"},
	}, http.StatusBadRequest, nil)
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"values": map[string]string{"unknown.key": "value"},
	}, http.StatusBadRequest, nil)

	// Rotating the backup-agent HMAC secret automatically preserves the old
	// secret as the accepted previous key until explicitly cleared.
	const rotatedHMAC = "rotated-hmac-secret-for-import-test"
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"values": map[string]string{settings.KeyBackupHMACSecret: rotatedHMAC},
	}, http.StatusOK, &updated)
	if currentItem := findSettingItem(t, updated.Items, settings.KeyBackupHMACSecret); !currentItem.Configured || currentItem.Value != "" {
		t.Fatalf("rotated HMAC secret should be configured and redacted: %+v", currentItem)
	}
	previousItem := findSettingItem(t, updated.Items, settings.KeyBackupHMACSecretPrevious)
	if !previousItem.Secret || !previousItem.Configured || previousItem.Value != "" {
		t.Fatalf("previous HMAC secret should be configured and redacted after rotation: %+v", previousItem)
	}
	if settings.Get(settings.KeyBackupHMACSecret) != rotatedHMAC {
		t.Fatal("rotated HMAC secret did not resolve as current")
	}
	if settings.Get(settings.KeyBackupHMACSecretPrevious) != legacyHMAC {
		t.Fatal("previous HMAC secret did not retain the prior current value")
	}
	var previousRows []*pbcore.Record
	if err := app.RecordQuery(settings.Collection).AndWhere(dbx.HashExp{"key": settings.KeyBackupHMACSecretPrevious}).All(&previousRows); err != nil || len(previousRows) != 1 {
		t.Fatalf("load previous hmac row: len=%d err=%v", len(previousRows), err)
	}
	if ciphertext := previousRows[0].GetString("secret_value"); ciphertext == "" || strings.Contains(ciphertext, legacyHMAC) || !strings.HasPrefix(ciphertext, "enc:v2:") {
		t.Fatal("previous HMAC secret was not stored as v2 ciphertext")
	}
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"clear": []string{settings.KeyBackupHMACSecretPrevious},
	}, http.StatusOK, &updated)
	if item := findSettingItem(t, updated.Items, settings.KeyBackupHMACSecretPrevious); item.Configured {
		t.Fatal("cleared previous HMAC secret still reported configured")
	}
	if settings.Get(settings.KeyBackupHMACSecretPrevious) != "" {
		t.Fatal("cleared previous HMAC secret still resolves")
	}

	// Clearing a secret replaces the ciphertext with an explicit empty row.
	doJSONAuth(t, http.MethodPut, base+"/api/settings/config", user.Token, map[string]any{
		"clear": []string{settings.KeyProviderDigitalOceanToken},
	}, http.StatusOK, &updated)
	if item := findSettingItem(t, updated.Items, settings.KeyProviderDigitalOceanToken); item.Configured {
		t.Fatal("cleared provider token still reported configured")
	}
	if settings.ProviderToken("digitalocean") != "" {
		t.Fatal("cleared provider token still resolves")
	}
}

func TestHostSSHKeyStoredEncrypted(t *testing.T) {
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "host-key-encryption")
	repos := testRepos(t, base)
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nfixture-private-key-material\n-----END OPENSSH PRIVATE KEY-----\n"
	host := &domain.Host{
		UserID:     user.UserID,
		Name:       "encrypted-key-host",
		AccessMode: domain.AccessModeSSH,
		IP:         "127.0.0.1",
		SSHUser:    "pcops",
		SSHPort:    22,
		SSHKey:     key,
		SetupMode:  domain.HostSetupAttach,
		Status:     domain.HostStatusRunning,
	}
	if err := repos.Hosts.Save(context.Background(), host); err != nil {
		t.Fatalf("save host: %v", err)
	}
	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	record, err := app.FindRecordById("hosts", host.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := record.GetString("ssh_key")
	if stored == "" || strings.Contains(stored, "BEGIN OPENSSH PRIVATE KEY") || !strings.HasPrefix(stored, "enc:v2:") {
		t.Fatalf("host ssh_key was not encrypted at rest: %q", stored)
	}
	loaded, err := repos.Hosts.GetByID(context.Background(), host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SSHKey != key {
		t.Fatal("host ssh_key did not decrypt back to the original value")
	}
}
