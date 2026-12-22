package controlplaneinstall

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemdUnitModes(t *testing.T) {
	proxy := RenderSystemdUnit(Options{TLSMode: ModeProxy, Domain: "pc.example.com", PublicURL: "https://pc.example.com"})
	if !strings.Contains(proxy, "ExecStart=/usr/local/bin/pocketcargo serve --http=127.0.0.1:8090") {
		t.Fatalf("proxy unit did not bind localhost: %s", proxy)
	}
	if strings.Contains(proxy, "AmbientCapabilities") {
		t.Fatalf("proxy unit should not need privileged port capability: %s", proxy)
	}
	goAuto := RenderSystemdUnit(Options{TLSMode: ModeGoAuto, Domain: "pc.example.com", PublicURL: "https://pc.example.com"})
	if !strings.Contains(goAuto, "ExecStart=/usr/local/bin/pocketcargo serve pc.example.com --http=0.0.0.0:80 --https=0.0.0.0:443") {
		t.Fatalf("go-auto unit args wrong: %s", goAuto)
	}
	if !strings.Contains(goAuto, "AmbientCapabilities=CAP_NET_BIND_SERVICE") {
		t.Fatalf("go-auto unit missing port capability: %s", goAuto)
	}
	httpOnly := RenderSystemdUnit(Options{TLSMode: ModeHTTP, PublicURL: "http://10.0.0.5"})
	if !strings.Contains(httpOnly, "ExecStart=/usr/local/bin/pocketcargo serve --http=0.0.0.0:80") || !strings.Contains(httpOnly, "CAP_NET_BIND_SERVICE") {
		t.Fatalf("http unit wrong: %s", httpOnly)
	}
}

func TestCaddyfileAndCustomCertificate(t *testing.T) {
	auto := RenderCaddyfile(Options{TLSMode: ModeCaddyAuto, Domain: "pc.example.com"})
	if strings.Contains(auto, "tls ") || !strings.Contains(auto, "reverse_proxy 127.0.0.1:8090") {
		t.Fatalf("unexpected auto Caddyfile: %s", auto)
	}
	custom := RenderCaddyfile(Options{TLSMode: ModeCaddyCert, Domain: "pc.example.com"})
	if !strings.Contains(custom, "tls /etc/caddy/certs/pocketcargo.crt /etc/caddy/certs/pocketcargo.key") {
		t.Fatalf("custom Caddyfile missing tls line: %s", custom)
	}
}

func TestMergeEnvPreservesSecretsAndGeneratesMissing(t *testing.T) {
	existing := map[string]string{"POCKETCARGO_MASTER_KEY": "existing-master", "CUSTOM": "value"}
	merged, err := MergeEnv(existing, Options{
		Version:   "v1.2.3",
		TLSMode:   ModeGoCert,
		PublicURL: "https://pc.example.com/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if merged["POCKETCARGO_MASTER_KEY"] != "existing-master" || merged["CUSTOM"] != "value" {
		t.Fatal("existing env values were not preserved")
	}
	hmac := merged["POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"]
	if len(hmac) != 64 {
		t.Fatalf("expected generated 32-byte hex HMAC secret, got %q", hmac)
	}
	if merged["POCKETCARGO_DATA_DIR"] != DataDir || merged["POCKETCARGO_UI_DIR"] != UIDir {
		t.Fatalf("runtime paths missing: %+v", merged)
	}
	if merged["POCKETCARGO_BACKUP_AGENT_ADMIN_URL"] != "https://pc.example.com" {
		t.Fatalf("public URL not normalized: %q", merged["POCKETCARGO_BACKUP_AGENT_ADMIN_URL"])
	}
	if merged["POCKETCARGO_BOOTSTRAP_RELEASE"] != "v1.2.3" {
		t.Fatalf("bootstrap release missing: %q", merged["POCKETCARGO_BOOTSTRAP_RELEASE"])
	}
	if merged["POCKETCARGO_TLS_CERT_FILE"] != TLSDir+"/pocketcargo.crt" || merged["POCKETCARGO_TLS_KEY_FILE"] != TLSDir+"/pocketcargo.key" {
		t.Fatalf("TLS paths missing: %+v", merged)
	}

	proxy, err := MergeEnv(map[string]string{"POCKETCARGO_TLS_CERT_FILE": "stale"}, Options{TLSMode: ModeProxy, PublicURL: "https://pc.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := proxy["POCKETCARGO_TLS_CERT_FILE"]; ok {
		t.Fatal("stale TLS env should be removed for proxy mode")
	}
	if len(proxy["POCKETCARGO_MASTER_KEY"]) != 64 || len(proxy["POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"]) != 64 {
		t.Fatalf("secrets should be generated for a fresh install: %+v", proxy)
	}
}

func TestRenderAndParseEnvFile(t *testing.T) {
	values := map[string]string{"B": "two words", "A": "one"}
	rendered := RenderEnvFile(values)
	if !strings.Contains(rendered, "A=\"one\"\n") || !strings.Contains(rendered, "B=\"two words\"\n") {
		t.Fatalf("unexpected env file: %q", rendered)
	}
	parsed := ParseEnvFile([]byte(rendered))
	if parsed["A"] != "one" || parsed["B"] != "two words" {
		t.Fatalf("env parse roundtrip failed: %+v", parsed)
	}
}

func TestRenderBackupScriptUsesRetention(t *testing.T) {
	script := RenderBackupScript(Options{BackupRetention: 3})
	if !strings.Contains(script, "RETENTION=3") || !strings.Contains(script, "sqlite3") || !strings.Contains(script, "pocketcargo.env") {
		t.Fatalf("unexpected backup script: %s", script)
	}
}

func writeZip(t *testing.T, path string, entries map[string]string, symlinkName string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if symlinkName != "" {
		header := &zip.FileHeader{Name: symlinkName}
		header.SetMode(os.ModeSymlink | 0777)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = entry.Write([]byte("/etc/passwd"))
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractUIArchiveRejectsUnsafeEntries(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "good.zip")
	writeZip(t, good, map[string]string{"index.html": "ok", "_app/main.js": "js"}, "")
	target := filepath.Join(root, "ui")
	if err := ExtractUIArchive(good, target); err != nil {
		t.Fatal(err)
	}
	if payload, err := os.ReadFile(filepath.Join(target, "index.html")); err != nil || string(payload) != "ok" {
		t.Fatalf("UI extraction failed: %v %q", err, payload)
	}

	traversal := filepath.Join(root, "traversal.zip")
	writeZip(t, traversal, map[string]string{"../escape": "bad", "index.html": "ok"}, "")
	if err := ExtractUIArchive(traversal, filepath.Join(root, "bad")); err == nil {
		t.Fatal("expected traversal rejection")
	}
	symlink := filepath.Join(root, "symlink.zip")
	writeZip(t, symlink, map[string]string{"index.html": "ok"}, "link")
	if err := ExtractUIArchive(symlink, filepath.Join(root, "bad2")); err == nil {
		t.Fatal("expected symlink rejection")
	}
	missingIndex := filepath.Join(root, "missing.zip")
	writeZip(t, missingIndex, map[string]string{"_app/main.js": "js"}, "")
	if err := ExtractUIArchive(missingIndex, filepath.Join(root, "bad3")); err == nil {
		t.Fatal("expected missing index.html rejection")
	}
}

func TestVerifyChecksums(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "pocketcargo-linux-amd64")
	content := []byte("binary fixture")
	if err := os.WriteFile(binary, content, 0755); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	checksums := filepath.Join(root, "checksums.txt")
	if err := os.WriteFile(checksums, []byte(hex.EncodeToString(digest[:])+"  pocketcargo-linux-amd64\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(checksums, map[string]string{binary: "pocketcargo-linux-amd64"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("changed"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(checksums, map[string]string{binary: "pocketcargo-linux-amd64"}); err == nil {
		t.Fatal("expected checksum mismatch")
	}
}

func TestOptionsValidation(t *testing.T) {
	if err := ValidateDomain("pc.example.com"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "https://pc.example.com", "pc.example.com/path", "bad domain", "pc..example.com"} {
		if err := ValidateDomain(invalid); err == nil {
			t.Fatalf("accepted invalid domain %q", invalid)
		}
	}
	if err := ValidatePublicURL("https://pc.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePublicURL("ftp://pc.example.com"); err == nil {
		t.Fatal("accepted non-HTTP public URL")
	}
}
