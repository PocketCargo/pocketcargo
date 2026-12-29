package pbapp

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	prouter "github.com/pocketbase/pocketbase/tools/router"
	"github.com/pocketcargo/pocketcargo/appkit"
)

func applyServeExtensions(e *core.ServeEvent, cfg appkit.Config) error {
	if err := configureCustomTLS(e, cfg); err != nil {
		return err
	}
	if uiDir := strings.TrimSpace(cfg.UIDir); uiDir != "" {
		return registerUIRoutes(e, uiDir)
	}
	return nil
}

func configureCustomTLS(e *core.ServeEvent, cfg appkit.Config) error {
	certFile := strings.TrimSpace(cfg.TLSCertFile)
	keyFile := strings.TrimSpace(cfg.TLSKeyFile)
	if certFile == "" && keyFile == "" {
		return nil
	}
	if certFile == "" || keyFile == "" {
		return errors.New("both POCKETCARGO_TLS_CERT_FILE and POCKETCARGO_TLS_KEY_FILE are required")
	}
	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("load TLS certificate and key: %w", err)
	}
	if e.Server == nil {
		return errors.New("HTTP server is not initialized")
	}
	var tlsConfig *tls.Config
	if e.Server.TLSConfig != nil {
		tlsConfig = e.Server.TLSConfig.Clone()
	} else {
		tlsConfig = &tls.Config{}
	}
	tlsConfig.MinVersion = tls.VersionTLS12
	tlsConfig.Certificates = []tls.Certificate{certificate}
	tlsConfig.GetCertificate = nil
	tlsConfig.GetConfigForClient = nil
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	e.Server.TLSConfig = tlsConfig
	return nil
}

func registerUIRoutes(e *core.ServeEvent, uiDir string) error {
	indexPath := filepath.Join(uiDir, "index.html")
	info, err := os.Stat(indexPath)
	if err != nil {
		return fmt.Errorf("POCKETCARGO_UI_DIR %q is not ready: %w", uiDir, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("POCKETCARGO_UI_DIR %q index.html must be a regular file", uiDir)
	}
	fsys := os.DirFS(uiDir)
	static := apis.Static(fsys, true)
	e.Router.Any("/", func(re *core.RequestEvent) error {
		if re.Request.Method != http.MethodGet && re.Request.Method != http.MethodHead {
			return prouter.NewNotFoundError("Not found", nil)
		}
		requestPath := re.Request.URL.Path
		if isBackendPath(requestPath) {
			return prouter.NewNotFoundError("Not found", nil)
		}
		clean := path.Clean("/" + requestPath)
		filename := strings.TrimPrefix(clean, "/")
		if filename == "" {
			filename = "index.html"
		}
		targetInfo, statErr := os.Lstat(filepath.Join(uiDir, filepath.FromSlash(filename)))
		isRegularFile := statErr == nil && targetInfo.Mode().IsRegular() && targetInfo.Mode()&os.ModeSymlink == 0
		switch {
		case clean == "/pc-config.js":
			re.Response.Header().Set("Cache-Control", "no-store")
		case strings.HasPrefix(clean, "/_app/immutable/") && isRegularFile:
			re.Response.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case clean == "/" || clean == "/index.html" || !isRegularFile:
			re.Response.Header().Set("Cache-Control", "no-cache")
		}
		re.Request.SetPathValue(apis.StaticWildcardParam, filename)
		return static(re)
	})
	return nil
}

func isBackendPath(requestPath string) bool {
	if requestPath == "/api" || strings.HasPrefix(requestPath, "/api/") {
		return true
	}
	if requestPath == "/_" || strings.HasPrefix(requestPath, "/_/") {
		return true
	}
	return requestPath == "/healthz"
}
