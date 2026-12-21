package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

func TestStoredSecretsReencryptWithPreviousMasterKey(t *testing.T) {
	oldKey := make([]byte, 32)
	newKey := make([]byte, 32)
	if _, err := rand.Read(oldKey); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(newKey); err != nil {
		t.Fatal(err)
	}
	t.Setenv("POCKETCARGO_MASTER_KEY", hex.EncodeToString(oldKey))
	t.Setenv("POCKETCARGO_MASTER_KEY_FILE", "")
	t.Setenv("POCKETCARGO_MASTER_KEY_PREVIOUS", "")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, baseURL, "master-key-rotation")
	repos := testRepos(t, baseURL)
	ctx := context.Background()

	hostKey := "-----BEGIN OPENSSH PRIVATE KEY-----\nfixture-rotation-key-material\n-----END OPENSSH PRIVATE KEY-----\n"
	host := &domain.Host{
		UserID:     user.UserID,
		Name:       "rotation-host",
		AccessMode: domain.AccessModeSSH,
		IP:         "203.0.113.10",
		SSHUser:    "pcops",
		SSHPort:    22,
		SSHKey:     hostKey,
		SetupMode:  domain.HostSetupAttach,
		Status:     domain.HostStatusRunning,
	}
	if err := repos.Hosts.Save(ctx, host); err != nil {
		t.Fatalf("save host: %v", err)
	}

	const settingValue = "rotation-setting-secret-value"
	var response map[string]any
	doJSONAuth(t, http.MethodPut, baseURL+"/api/settings/config", user.Token, map[string]any{
		"values": map[string]string{settings.KeyBackupHMACSecret: settingValue},
	}, http.StatusOK, &response)

	value, _ := testApps.Load(baseURL)
	app := value.(pbcore.App)
	oldHostRecord, err := app.FindRecordById("hosts", host.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldCiphertext := oldHostRecord.GetString("ssh_key")
	oldSettingRows := []*pbcore.Record{}
	if err := app.RecordQuery(settings.Collection).AndWhere(dbx.HashExp{"key": settings.KeyBackupHMACSecret}).All(&oldSettingRows); err != nil || len(oldSettingRows) != 1 {
		t.Fatalf("load setting row: len=%d err=%v", len(oldSettingRows), err)
	}
	oldSettingCiphertext := oldSettingRows[0].GetString("secret_value")
	if !strings.HasPrefix(oldCiphertext, "enc:v2:") || !strings.HasPrefix(oldSettingCiphertext, "enc:v2:") {
		t.Fatal("fixture secrets were not stored as v2 ciphertext")
	}

	t.Setenv("POCKETCARGO_MASTER_KEY", hex.EncodeToString(newKey))
	t.Setenv("POCKETCARGO_MASTER_KEY_PREVIOUS", hex.EncodeToString(oldKey))
	hosts, _, settingsCount, _, err := pbstore.MigrateStoredSecrets(app)
	if err != nil {
		t.Fatalf("migrate stored secrets: %v", err)
	}
	if hosts != 1 || settingsCount < 1 {
		t.Fatalf("unexpected migration counts: hosts=%d settings=%d", hosts, settingsCount)
	}
	newHostRecord, err := app.FindRecordById("hosts", host.ID)
	if err != nil {
		t.Fatal(err)
	}
	newCiphertext := newHostRecord.GetString("ssh_key")
	if newCiphertext == oldCiphertext || newCiphertext == hostKey || !strings.HasPrefix(newCiphertext, "enc:v2:") {
		t.Fatal("host secret was not re-encrypted")
	}
	newSettingRows := []*pbcore.Record{}
	if err := app.RecordQuery(settings.Collection).AndWhere(dbx.HashExp{"key": settings.KeyBackupHMACSecret}).All(&newSettingRows); err != nil || len(newSettingRows) != 1 {
		t.Fatalf("reload setting row: len=%d err=%v", len(newSettingRows), err)
	}
	if newSettingRows[0].GetString("secret_value") == oldSettingCiphertext {
		t.Fatal("setting secret was not re-encrypted")
	}

	// After removing the previous key, startup-style refresh and host reads
	// must still decrypt the re-encrypted values with the current key only.
	t.Setenv("POCKETCARGO_MASTER_KEY_PREVIOUS", "")
	if err := settings.Refresh(app); err != nil {
		t.Fatalf("refresh settings with current key only: %v", err)
	}
	if settings.Get(settings.KeyBackupHMACSecret) != settingValue {
		t.Fatal("re-encrypted setting did not decrypt with the current key")
	}
	freshRepos := testRepos(t, baseURL)
	loadedHost, err := freshRepos.Hosts.GetByID(ctx, host.ID)
	if err != nil {
		t.Fatalf("load host with current key only: %v", err)
	}
	if loadedHost.SSHKey != hostKey {
		t.Fatal("re-encrypted host key did not decrypt with the current key")
	}
}
