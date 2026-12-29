package controlplaneinstall

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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
	for _, expected := range []string{
		"RETENTION=3",
		"for db in data.db auxiliary.db logs.db",
		".timeout 5000",
		"pocketcargo.env",
		"pocketcargo.master.key",
		"chown -hR \"$SERVICE_USER:$SERVICE_USER\"",
		"runuser -u \"$SERVICE_USER\"",
		"mktemp \"${BACKUP_DIR}/.archive-",
		"mv -f \"$tmp_archive\" \"$archive\"",
		"changed while being archived",
		"refusing to create an incomplete backup",
	} {
		if !strings.Contains(script, expected) {
			t.Fatalf("backup script missing %q: %s", expected, script)
		}
	}
	if strings.Contains(script, "find \"$DATA_DIR\" -type f -name '*.db'") {
		t.Fatal("backup script still sweeps arbitrary uploaded .db files")
	}
}

func TestRenderBackupScriptSyntax(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is unavailable")
	}
	command := exec.Command("bash", "-n")
	command.Stdin = strings.NewReader(RenderBackupScript(Options{BackupRetention: 7}))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("backup script syntax error: %v: %s", err, output)
	}
}

func TestRenderBackupScriptExecutesOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux GNU find/tar and bash")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is unavailable")
	}
	dir := t.TempDir()
	envFile := filepath.Join(dir, "pocketcargo.env")
	if err := os.WriteFile(envFile, []byte("POCKETCARGO_MASTER_KEY=\"test-only-key\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(dir, "backup.sh")
	if err := os.WriteFile(scriptPath, []byte(RenderBackupScript(Options{BackupRetention: 2})), 0700); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(dir, "backups")
	command := exec.Command("bash", scriptPath)
	command.Env = append(os.Environ(),
		"POCKETCARGO_BACKUP_DATA_DIR="+filepath.Join(dir, "missing-pb-data"),
		"POCKETCARGO_BACKUP_ENV_FILE="+envFile,
		"POCKETCARGO_BACKUP_DIR="+backupDir,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("backup script failed: %v: %s", err, output)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	var archivePath string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tar.gz") {
			if archivePath != "" {
				t.Fatalf("expected one backup archive, got %s and %s", archivePath, entry.Name())
			}
			archivePath = filepath.Join(backupDir, entry.Name())
		}
	}
	if archivePath == "" {
		t.Fatalf("backup archive was not created: %v", entries)
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("archive mode = %o, want 600", info.Mode().Perm())
	}
	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	foundEnv := false
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Name == "./pocketcargo.env" {
			payload, err := io.ReadAll(tarReader)
			if err != nil {
				t.Fatal(err)
			}
			if string(payload) != "POCKETCARGO_MASTER_KEY=\"test-only-key\"\n" {
				t.Fatalf("unexpected env payload: %q", payload)
			}
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatal("archive is missing pocketcargo.env")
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

func TestCaddyfileManagedBlockPreservesExistingSites(t *testing.T) {
	existing := "app.example.com {\n    respond \"hello\"\n}\n"
	merged := caddyfileWithManagedBlock(existing)
	if !strings.Contains(merged, "app.example.com") || !strings.Contains(merged, caddyImportLine) {
		t.Fatalf("managed block did not preserve existing site: %s", merged)
	}
	removed, ok := caddyfileWithoutManagedBlock(merged)
	if !ok || !strings.Contains(removed, "app.example.com") || strings.Contains(removed, caddyBeginMarker) {
		t.Fatalf("managed block removal failed: ok=%v content=%s", ok, removed)
	}
	empty, ok := caddyfileWithoutManagedBlock(managedCaddyBlock() + "\n")
	if !ok || empty != "" {
		t.Fatalf("expected empty non-managed content, got %q ok=%v", empty, ok)
	}
	defaultCaddy := "# default\n:80 {\n    root * /usr/share/caddy\n    file_server\n}\n"
	if !isDefaultCaddyfile(defaultCaddy) {
		t.Fatal("package default Caddyfile should be detected")
	}
	if isDefaultCaddyfile(existing) {
		t.Fatal("custom Caddyfile must not be treated as package default")
	}
}

func TestValidateTLSPairChecksDomainAndValidity(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeTestCertificate(t, dir, "pc.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err := validateTLSPair(certPath, keyPath, "pc.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := validateTLSPair(certPath, keyPath, "other.example.com"); err == nil {
		t.Fatal("expected hostname mismatch rejection")
	}
	expiredCert, expiredKey := writeTestCertificate(t, dir, "pc.example.com", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	if err := validateTLSPair(expiredCert, expiredKey, "pc.example.com"); err == nil {
		t.Fatal("expected expired certificate rejection")
	}
}

func TestHasCoreUserDetectsUsersAndUninitializedDB(t *testing.T) {
	dir := t.TempDir()
	hasUser, err := HasCoreUser(t.Context(), dir)
	if err != nil || hasUser {
		t.Fatalf("missing data dir should mean no user: %v %v", hasUser, err)
	}
	dbPath := filepath.Join(dir, "data.db")
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if hasUser, err = HasCoreUser(t.Context(), dir); err != nil || hasUser {
		t.Fatalf("empty users table should mean no user: %v %v", hasUser, err)
	}
	if _, err := db.Exec(`INSERT INTO users (id) VALUES ('u1')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if hasUser, err = HasCoreUser(t.Context(), dir); err != nil || !hasUser {
		t.Fatalf("inserted user should be detected: %v %v", hasUser, err)
	}
}

func TestCaddyDefaultCommentsAndGlobalBlocks(t *testing.T) {
	stock := "# The Caddyfile\n# reverse_proxy localhost:8080\n# import example.caddy\n:80 {\n    root * /usr/share/caddy\n    file_server\n}\n"
	if !isDefaultCaddyfile(stock) {
		t.Fatal("stock Caddyfile with commented examples should be treated as default")
	}
	commented := "# :80 {\n#     root * /usr/share/caddy\n#     file_server\n# }\n"
	if !isDefaultCaddyfile(commented) {
		t.Fatal("comment-only stock Caddyfile should be treated as default")
	}
	if caddyfileHasActiveContent("{\n    email admin@example.com\n}\n") {
		t.Fatal("global options block should not count as an active site")
	}
	if caddyfileHasActiveContent("(common) {\n    header X-Test 1\n}\n") {
		t.Fatal("named snippet should not count as an active site")
	}
	if !caddyfileHasActiveContent("{\n    email admin@example.com\n}\nexample.com {\n    respond hi\n}\n") {
		t.Fatal("site block after global options must be detected")
	}
	commentedMarker := "# BEGIN PocketCargo (managed by installer)\nexample.com {\n    respond hi\n}\n"
	if caddyfileHasManagedBlock(commentedMarker) {
		t.Fatal("a comment mentioning the marker must not be treated as a managed block")
	}
}

func TestValidateMasterKeyFileForService(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "master.key")
	if err := os.WriteFile(keyFile, []byte("test-key-material\n"), 0600); err != nil {
		t.Fatal(err)
	}
	uid, gid := os.Getuid(), os.Getgid()
	if err := validateMasterKeyFileForService(keyFile, uid, gid); err != nil {
		t.Fatalf("readable absolute key file should be accepted: %v", err)
	}
	if err := validateMasterKeyFileForService("relative.key", uid, gid); err == nil {
		t.Fatal("relative master key path must be rejected")
	}
	if err := validateMasterKeyFileForService("/root/master.key", uid, gid); err == nil {
		t.Fatal("master key path under /root must be rejected")
	}
	if err := os.Chmod(keyFile, 0000); err != nil {
		t.Fatal(err)
	}
	if err := validateMasterKeyFileForService(keyFile, uid, gid); err == nil {
		t.Fatal("unreadable master key file must be rejected")
	}
	if err := os.Chmod(keyFile, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestHasCoreUserDoesNotTouchWALDataDirectory(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "data.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (id) VALUES ('u1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "data.db-wal")); err != nil {
		t.Fatalf("expected WAL sidecar before inspection: %v", err)
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	hasUser, err := HasCoreUser(t.Context(), dir)
	if err != nil || !hasUser {
		t.Fatalf("expected existing user from WAL database: has=%v err=%v", hasUser, err)
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("inspection changed data directory: before=%v after=%v", before, after)
	}
	for i := range before {
		if before[i].Name() != after[i].Name() {
			t.Fatalf("inspection changed data directory entries: before=%v after=%v", before, after)
		}
	}
}

func TestExtractUIArchiveRejectsIndexDirectory(t *testing.T) {
	root := t.TempDir()
	archivePath := filepath.Join(root, "index-dir.zip")
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	header := &zip.FileHeader{Name: "index.html/"}
	header.SetMode(os.ModeDir | 0755)
	if _, err := writer.CreateHeader(header); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ExtractUIArchive(archivePath, filepath.Join(root, "ui")); err == nil {
		t.Fatal("expected index.html directory to be rejected")
	}
}

func TestValidGoAutoRedirect(t *testing.T) {
	if !validGoAutoRedirect("https://pc.example.com/healthz", "pc.example.com") {
		t.Fatal("expected matching HTTPS redirect to be accepted")
	}
	if validGoAutoRedirect("https://127.0.0.1/healthz", "pc.example.com") {
		t.Fatal("localhost redirect must be rejected")
	}
	if validGoAutoRedirect("http://pc.example.com/healthz", "pc.example.com") {
		t.Fatal("plain HTTP redirect must be rejected")
	}
}

func writeTestCertificate(t *testing.T, dir, domain string, notBefore, notAfter time.Time) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: domain},
		DNSNames:     []string{domain},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "cert-"+domain+"-"+notBefore.Format("150405")+".pem")
	keyPath := filepath.Join(dir, "key-"+domain+"-"+notBefore.Format("150405")+".pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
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

func TestValidateMasterKeySetup(t *testing.T) {
	if err := validateMasterKeySetup(map[string]string{}, true); err == nil {
		t.Fatal("existing data without a master key must be rejected")
	}
	if err := validateMasterKeySetup(map[string]string{}, false); err != nil {
		t.Fatalf("fresh install should not require a master key: %v", err)
	}
	if err := validateMasterKeySetup(map[string]string{"POCKETCARGO_MASTER_KEY": "hex-key"}, true); err != nil {
		t.Fatalf("inline master key should be accepted: %v", err)
	}
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.key")
	if err := validateMasterKeySetup(map[string]string{"POCKETCARGO_MASTER_KEY_FILE": missing}, true); err == nil {
		t.Fatal("missing master key file must be rejected")
	}
	keyFile := filepath.Join(dir, "master.key")
	if err := os.WriteFile(keyFile, []byte("test-key-material\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateMasterKeySetup(map[string]string{"POCKETCARGO_MASTER_KEY_FILE": keyFile}, true); err != nil {
		t.Fatalf("readable master key file should be accepted: %v", err)
	}
}
