package ingress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	dnsruntime "github.com/pocketcargo/pocketcargo/internal/runtime/dns"
)

var (
	ErrInvalidCertMode      = errors.New("invalid domain certificate mode")
	ErrOriginCertRequired   = errors.New("origin certificate mode requires an uploaded certificate and private key")
	ErrDNS01RequiresManaged = errors.New("dns01 certificate mode requires a Cloudflare token that can manage the domain")
)

// AutoDefaultBase returns the configured base suffix when automatic instance
// subdomains can be managed with the current DNS settings and token.
func AutoDefaultBase(ctx context.Context) (string, bool) {
	cfg := FromSettings()
	if !cfg.Enabled || cfg.BaseDomain == "" {
		return "", false
	}
	if err := cfg.Validate(); err != nil {
		return "", false
	}
	if dnsruntime.CurrentMode() != "cloudflare" {
		return "", false
	}
	cf := dnsruntime.NewCloudflareFromSettings()
	if !cf.Enabled() {
		return "", false
	}
	if err := cf.ZoneForDomain(ctx, cfg.BaseDomain); err != nil {
		return "", false
	}
	return cfg.BaseDomain, true
}

func GenerateDefaultDomain(instanceID, base string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(instanceID))
	base = NormalizeDomain(base)
	if id == "" || base == "" {
		return "", errors.New("instance ID and base domain are required")
	}
	candidate := id + "." + base
	if len(candidate) > 253 || !ValidDomain(candidate) {
		return "", fmt.Errorf("invalid generated default domain %q", candidate)
	}
	return candidate, nil
}

// UpsertDefaultDomain creates or updates the A record for a generated default
// instance domain.
func UpsertDefaultDomain(ctx context.Context, fqdn, hostIP string) error {
	cf := dnsruntime.NewCloudflareFromSettings()
	if !cf.Enabled() {
		return errors.New("cloudflare dns is not configured")
	}
	return cf.UpsertARecord(ctx, fqdn, hostIP)
}

// SyncCustomDomain records or validates the DNS record for a custom domain and
// selects the certificate mode. When the configured Cloudflare token cannot
// manage the domain's zone, DNS remains manual and the mode falls back to
// HTTP-01 or an uploaded origin certificate.
func SyncCustomDomain(ctx context.Context, domainName, hostIP, requestedMode string, hasOriginCert bool) (bool, string, error) {
	domainName = NormalizeDomain(domainName)
	if domainName == "" {
		return false, "", nil
	}
	if !ValidDomain(domainName) {
		return false, "", errors.New("invalid custom domain")
	}
	requestedMode = strings.ToLower(strings.TrimSpace(requestedMode))
	if requestedMode == "" {
		requestedMode = CertModeAuto
	}
	switch requestedMode {
	case CertModeAuto, CertModeHTTP01, CertModeDNS01, CertModeOrigin:
	default:
		return false, "", fmt.Errorf("%w: %q", ErrInvalidCertMode, requestedMode)
	}
	if requestedMode == CertModeOrigin && !hasOriginCert {
		return false, "", ErrOriginCertRequired
	}

	managed := false
	cf := dnsruntime.NewCloudflareFromSettings()
	if dnsruntime.CurrentMode() == "cloudflare" && cf.Enabled() {
		err := cf.UpsertARecord(ctx, domainName, hostIP)
		if err == nil {
			managed = true
		} else if errors.Is(err, dnsruntime.ErrZoneNotAccessible) {
			managed = false
		} else {
			return false, "", fmt.Errorf("configure DNS record for %s: %w", domainName, err)
		}
	}

	certMode := requestedMode
	switch requestedMode {
	case CertModeHTTP01, CertModeOrigin:
		// explicit
	case CertModeDNS01:
		if !managed {
			return false, "", fmt.Errorf("%w: %s", ErrDNS01RequiresManaged, domainName)
		}
	case CertModeAuto:
		switch {
		case managed:
			certMode = CertModeDNS01
		case hasOriginCert:
			certMode = CertModeOrigin
		default:
			certMode = CertModeHTTP01
		}
	}
	return managed, certMode, nil
}

func DeleteDomainRecord(ctx context.Context, domainName string) error {
	domainName = NormalizeDomain(domainName)
	if domainName == "" {
		return nil
	}
	cf := dnsruntime.NewCloudflareFromSettings()
	if !cf.Enabled() {
		return nil
	}
	err := cf.DeleteARecord(ctx, domainName)
	if errors.Is(err, dnsruntime.ErrZoneNotAccessible) {
		return nil
	}
	return err
}

// CleanupInstanceDomains removes DNS records that were created or managed by
// the control plane. Manual records are intentionally left untouched.
func CleanupInstanceDomains(ctx context.Context, instance *domain.Instance) error {
	if instance == nil {
		return nil
	}
	var errs []error
	if instance.DefaultDomain != "" {
		if err := DeleteDomainRecord(ctx, instance.DefaultDomain); err != nil {
			errs = append(errs, err)
		}
	}
	if instance.Domain != "" && instance.DomainDNSManaged {
		if err := DeleteDomainRecord(ctx, instance.Domain); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ValidateOriginCertificate verifies that certPEM/keyPEM form a valid,
// unexpired certificate covering domainName.
func ValidateOriginCertificate(certPEM, keyPEM, domainName string) error {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" || keyPEM == "" {
		return errors.New("certificate and private key are required")
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return fmt.Errorf("invalid certificate/key pair: %w", err)
	}
	if len(pair.Certificate) == 0 {
		return errors.New("certificate chain is empty")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("parse certificate: %w", err)
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) {
		return errors.New("certificate is not valid yet")
	}
	if now.After(leaf.NotAfter) {
		return errors.New("certificate is expired")
	}
	domainName = NormalizeDomain(domainName)
	if domainName != "" {
		if err := leaf.VerifyHostname(domainName); err != nil {
			return fmt.Errorf("certificate does not cover %s", domainName)
		}
	}
	// Ensure the PEM block is well-formed as well.
	if block, _ := pem.Decode([]byte(certPEM)); block == nil {
		return errors.New("certificate PEM is invalid")
	}
	return nil
}
