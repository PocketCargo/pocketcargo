package controlplaneinstall

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type TLSMode string

const (
	ModeCaddyAuto TLSMode = "caddy-auto"
	ModeCaddyCert TLSMode = "caddy-cert"
	ModeProxy     TLSMode = "proxy"
	ModeGoAuto    TLSMode = "go-auto"
	ModeGoCert    TLSMode = "go-cert"
	ModeHTTP      TLSMode = "http"
)

const (
	ServiceUser       = "pocketcargo"
	AppDir            = "/var/lib/pocketcargo"
	DataDir           = "/var/lib/pocketcargo/pb_data"
	UIDir             = "/var/lib/pocketcargo/ui"
	EnvFile           = "/etc/pocketcargo.env"
	TLSDir            = "/etc/pocketcargo/tls"
	BinaryInstallPath = "/usr/local/bin/pocketcargo"
	SystemdDir        = "/etc/systemd/system"
	MainUnitPath      = "/etc/systemd/system/pocketcargo.service"
	CaddyDir          = "/etc/caddy"
	CaddyCertDir      = "/etc/caddy/certs"
	CaddyfilePath     = "/etc/caddy/Caddyfile"
	CaddySitePath     = "/etc/caddy/pocketcargo.caddy"
	BackupDir         = "/var/backups/pocketcargo"
	BackupLibDir      = "/usr/local/lib/pocketcargo"
	BackupScriptPath  = "/usr/local/lib/pocketcargo/backup.sh"
	BackupUnitPath    = "/etc/systemd/system/pocketcargo-backup.service"
	BackupTimerPath   = "/etc/systemd/system/pocketcargo-backup.timer"
)

type Options struct {
	Version         string
	SourceDir       string
	BinaryPath      string
	UIArchivePath   string
	ChecksumsPath   string
	TLSMode         TLSMode
	Domain          string
	CertFile        string
	KeyFile         string
	PublicURL       string
	AdminEmail      string
	AdminPassword   string
	AdminName       string
	BackupRetention int
	OpenFirewall    bool
	FirewallPorts   []string
	DryRun          bool
}

func (o *Options) Normalize() {
	o.Version = strings.TrimSpace(o.Version)
	o.SourceDir = strings.TrimSpace(o.SourceDir)
	o.BinaryPath = strings.TrimSpace(o.BinaryPath)
	o.UIArchivePath = strings.TrimSpace(o.UIArchivePath)
	o.ChecksumsPath = strings.TrimSpace(o.ChecksumsPath)
	o.Domain = strings.TrimSpace(o.Domain)
	o.CertFile = strings.TrimSpace(o.CertFile)
	o.KeyFile = strings.TrimSpace(o.KeyFile)
	o.PublicURL = strings.TrimRight(strings.TrimSpace(o.PublicURL), "/")
	o.AdminEmail = strings.TrimSpace(o.AdminEmail)
	o.AdminName = strings.TrimSpace(o.AdminName)
	if o.BackupRetention <= 0 {
		o.BackupRetention = 7
	}
	if o.PublicURL == "" {
		switch o.TLSMode {
		case ModeCaddyAuto, ModeCaddyCert, ModeGoAuto, ModeGoCert:
			if o.Domain != "" {
				o.PublicURL = "https://" + o.Domain
			}
		case ModeHTTP:
			if o.Domain != "" {
				o.PublicURL = "http://" + o.Domain
			}
		}
	}
	if o.SourceDir != "" {
		if o.BinaryPath == "" {
			o.BinaryPath = filepath.Join(o.SourceDir, "pocketcargo-linux-amd64")
		}
		if o.UIArchivePath == "" {
			o.UIArchivePath = filepath.Join(o.SourceDir, "pocketcargo-ui-"+o.Version+".zip")
		}
		if o.ChecksumsPath == "" {
			o.ChecksumsPath = filepath.Join(o.SourceDir, "checksums.txt")
		}
	}
}

var domainPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

func validateDomain(domain string) error {
	if domain == "" {
		return errors.New("domain is required")
	}
	if strings.Contains(domain, "://") || strings.ContainsAny(domain, "/: \t\r\n") || !domainPattern.MatchString(domain) || strings.Contains(domain, "..") {
		return fmt.Errorf("invalid domain %q", domain)
	}
	return nil
}

func validateHTTPURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.Fragment != "" {
		return fmt.Errorf("invalid public URL %q", raw)
	}
	return nil
}

func ValidateDomain(value string) error { return validateDomain(strings.TrimSpace(value)) }

func ValidatePublicURL(value string) error { return validateHTTPURL(strings.TrimSpace(value)) }

func (o Options) Validate() error {
	if o.Version == "" {
		return errors.New("release version is required")
	}
	switch o.TLSMode {
	case ModeCaddyAuto, ModeGoAuto:
		if err := validateDomain(o.Domain); err != nil {
			return err
		}
	case ModeCaddyCert, ModeGoCert:
		if err := validateDomain(o.Domain); err != nil {
			return err
		}
		if o.CertFile == "" || o.KeyFile == "" {
			return errors.New("certificate and key file paths are required")
		}
		if err := validateTLSPair(o.CertFile, o.KeyFile, o.Domain); err != nil {
			return err
		}
	case ModeProxy:
		if err := validateHTTPURL(o.PublicURL); err != nil {
			return err
		}
	case ModeHTTP:
		if err := validateHTTPURL(o.PublicURL); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported TLS mode %q", o.TLSMode)
	}
	if o.TLSMode != ModeProxy && o.TLSMode != ModeHTTP {
		if err := validateHTTPURL(o.PublicURL); err != nil {
			return err
		}
	}
	if o.AdminEmail != "" || o.AdminPassword != "" {
		if o.AdminEmail == "" || o.AdminPassword == "" {
			return errors.New("both admin email and password are required to create the initial user")
		}
	}
	if o.DryRun {
		return nil
	}
	if o.SourceDir == "" && (o.BinaryPath == "" || o.UIArchivePath == "" || o.ChecksumsPath == "") {
		return errors.New("source-dir or explicit binary, UI archive, and checksums paths are required")
	}
	if _, err := os.Stat(o.BinaryPath); err != nil {
		return fmt.Errorf("binary is unavailable: %w", err)
	}
	if _, err := os.Stat(o.UIArchivePath); err != nil {
		return fmt.Errorf("UI archive is unavailable: %w", err)
	}
	if _, err := os.Stat(o.ChecksumsPath); err != nil {
		return fmt.Errorf("checksums file is unavailable: %w", err)
	}
	return nil
}

func (o Options) NeedsPrivilegedPorts() bool {
	switch o.TLSMode {
	case ModeGoAuto, ModeGoCert, ModeHTTP:
		return true
	default:
		return false
	}
}

func (o Options) UsesCaddy() bool {
	return o.TLSMode == ModeCaddyAuto || o.TLSMode == ModeCaddyCert
}

func generateSecretHex(bytesCount int) (string, error) {
	raw := make([]byte, bytesCount)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func validateTLSPair(certFile, keyFile, domain string) error {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("invalid certificate or key: %w", err)
	}
	if len(pair.Certificate) == 0 {
		return errors.New("certificate file contains no certificate")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("parse certificate: %w", err)
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return errors.New("certificate is not currently valid")
	}
	if err := leaf.VerifyHostname(domain); err != nil {
		return fmt.Errorf("certificate does not match %s: %w", domain, err)
	}
	return nil
}
