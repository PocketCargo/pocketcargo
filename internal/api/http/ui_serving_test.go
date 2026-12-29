package httpapi_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSameOriginUIServing(t *testing.T) {
	uiDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<html>PocketCargo UI</html>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "pc-config.js"), []byte("window.POCKETCARGO_CONFIG = { apiBaseURL: '' };"), 0644); err != nil {
		t.Fatal(err)
	}
	assetDir := filepath.Join(uiDir, "_app", "immutable")
	if err := os.MkdirAll(assetDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetDir, "app.js"), []byte("console.log('ui');"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("POCKETCARGO_UI_DIR", uiDir)
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	get := func(path string) (*http.Response, string) {
		t.Helper()
		resp, err := http.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return resp, string(body)
	}

	if resp, body := get("/"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "PocketCargo UI") || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("unexpected root response: status=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	if resp, body := get("/instances/abc"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "PocketCargo UI") || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("SPA fallback failed: status=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	if resp, body := get("/_app/immutable/missing.js"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "PocketCargo UI") || strings.Contains(resp.Header.Get("Cache-Control"), "immutable") || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("missing immutable asset fallback promoted to immutable cache: status=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	if resp, body := get("/pc-config.js"); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, "apiBaseURL") {
		t.Fatalf("pc-config response failed: status=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	if resp, body := get("/_app/immutable/%2e%2e/pc-config.js"); strings.Contains(resp.Header.Get("Cache-Control"), "immutable") || strings.Contains(body, "apiBaseURL") && resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("encoded traversal bypassed pc-config cache policy: status=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	if resp, body := get("/_app/immutable/app.js"); resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") || body != "console.log('ui');" {
		t.Fatalf("asset response failed: status=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	if resp, body := get("/api/does-not-exist"); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "PocketCargo UI") {
		t.Fatalf("unknown API path must not serve UI: status=%d body=%q", resp.StatusCode, body)
	}
	if resp, body := get("/healthz"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "ok") {
		t.Fatalf("healthz failed: status=%d body=%q", resp.StatusCode, body)
	}
}
