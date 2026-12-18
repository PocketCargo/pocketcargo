package ingress

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestOptionsForInstanceLabels(t *testing.T) {
	instance := &domain.Instance{
		ID:               "abc123",
		Domain:           "app.example.com",
		DefaultDomain:    "abc123.dev.example.com",
		DomainDNSManaged: true,
		DomainCertMode:   CertModeAuto,
	}
	options, err := OptionsForInstance(instance)
	if err != nil {
		t.Fatalf("OptionsForInstance() error = %v", err)
	}
	if options.Network != "pc-public" {
		t.Fatalf("network = %q, want pc-public", options.Network)
	}
	if options.Labels["traefik.enable"] != "true" {
		t.Fatalf("missing traefik.enable label: %#v", options.Labels)
	}
	if options.Labels["traefik.http.services.pc-abc123.loadbalancer.server.port"] != "8090" {
		t.Fatalf("missing service port label: %#v", options.Labels)
	}
	var secureRules []string
	for key, value := range options.Labels {
		if strings.Contains(key, ".routers.") && strings.HasSuffix(key, ".rule") {
			secureRules = append(secureRules, value)
		}
		if strings.HasSuffix(key, ".tls.certresolver") && value != ResolverDNS01 {
			t.Fatalf("unexpected resolver %q for %s", value, key)
		}
	}
	if len(secureRules) != 4 {
		t.Fatalf("expected 4 router rules (2 per domain), got %d: %v", len(secureRules), secureRules)
	}
	if ContainerHash(options.Labels) == "" || options.Hash == "" {
		t.Fatalf("expected non-empty ingress hash")
	}
}

func TestOptionsForInstanceExplicitCertificateModes(t *testing.T) {
	httpOnly := &domain.Instance{ID: "http01id", Domain: "http.example.com", DomainCertMode: CertModeHTTP01}
	options, err := OptionsForInstance(httpOnly)
	if err != nil {
		t.Fatalf("http01 OptionsForInstance() error = %v", err)
	}
	foundHTTP := false
	for key, value := range options.Labels {
		if strings.HasSuffix(key, ".tls.certresolver") {
			foundHTTP = true
			if value != ResolverHTTP01 {
				t.Fatalf("expected http01 resolver, got %q", value)
			}
		}
	}
	if !foundHTTP {
		t.Fatalf("expected http01 resolver label")
	}

	origin := &domain.Instance{ID: "originid", Domain: "origin.example.com", DomainCertMode: CertModeOrigin, DomainTLSCert: "cert", DomainTLSKey: "key"}
	options, err = OptionsForInstance(origin)
	if err != nil {
		t.Fatalf("origin OptionsForInstance() error = %v", err)
	}
	for key := range options.Labels {
		if strings.HasSuffix(key, ".tls.certresolver") {
			t.Fatalf("origin mode should not configure a certresolver: %s", key)
		}
	}
}

func TestOptionsForInstanceNoRoutes(t *testing.T) {
	options, err := OptionsForInstance(&domain.Instance{ID: "abc123"})
	if err != nil {
		t.Fatalf("OptionsForInstance() error = %v", err)
	}
	if len(options.Labels) != 0 || options.Network != "" {
		t.Fatalf("expected empty options without domains, got %#v", options)
	}
}

func TestResolveCustomCertMode(t *testing.T) {
	cases := []struct {
		name     string
		instance *domain.Instance
		want     string
	}{
		{name: "managed auto", instance: &domain.Instance{DomainCertMode: CertModeAuto, DomainDNSManaged: true}, want: CertModeDNS01},
		{name: "auto with cert", instance: &domain.Instance{DomainCertMode: CertModeAuto, DomainTLSCert: "c", DomainTLSKey: "k"}, want: CertModeOrigin},
		{name: "auto fallback", instance: &domain.Instance{DomainCertMode: CertModeAuto}, want: CertModeHTTP01},
		{name: "explicit http01", instance: &domain.Instance{DomainCertMode: CertModeHTTP01, DomainDNSManaged: true}, want: CertModeHTTP01},
		{name: "explicit dns01", instance: &domain.Instance{DomainCertMode: CertModeDNS01}, want: CertModeDNS01},
		{name: "explicit origin", instance: &domain.Instance{DomainCertMode: CertModeOrigin}, want: CertModeOrigin},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveCustomCertMode(tc.instance); got != tc.want {
				t.Fatalf("ResolveCustomCertMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRoutesForInstanceDeduplicatesDomains(t *testing.T) {
	instance := &domain.Instance{ID: "abc123", DefaultDomain: "same.example.com", Domain: "same.example.com", DomainCertMode: CertModeHTTP01}
	routes := RoutesForInstance(instance)
	if len(routes) != 1 {
		t.Fatalf("expected one route, got %#v", routes)
	}
	if routes[0].CertMode != CertModeDNS01 {
		t.Fatalf("expected default-domain DNS01 route, got %q", routes[0].CertMode)
	}
}

func TestGenerateDefaultDomain(t *testing.T) {
	generated, err := GenerateDefaultDomain("abc123", "Dev.Example.com.")
	if err != nil {
		t.Fatalf("GenerateDefaultDomain() error = %v", err)
	}
	if generated != "abc123.dev.example.com" {
		t.Fatalf("generated = %q", generated)
	}
	if _, err := GenerateDefaultDomain("", "dev.example.com"); err == nil {
		t.Fatalf("expected error for empty instance ID")
	}
}

func TestSyncCustomDomainFallbacks(t *testing.T) {
	t.Setenv("POCKETCARGO_DNS_MODE", "cloudflare")
	t.Setenv("CF_API_TOKEN", "")
	t.Setenv("CLOUDFLARE_API_TOKEN", "")

	managed, mode, err := SyncCustomDomain(context.Background(), "app.example.com", "203.0.113.10", CertModeAuto, false)
	if err != nil {
		t.Fatalf("auto sync error = %v", err)
	}
	if managed || mode != CertModeHTTP01 {
		t.Fatalf("expected manual http01 fallback, got managed=%v mode=%q", managed, mode)
	}

	managed, mode, err = SyncCustomDomain(context.Background(), "app.example.com", "203.0.113.10", CertModeAuto, true)
	if err != nil {
		t.Fatalf("auto origin sync error = %v", err)
	}
	if managed || mode != CertModeOrigin {
		t.Fatalf("expected manual origin fallback, got managed=%v mode=%q", managed, mode)
	}

	if _, _, err := SyncCustomDomain(context.Background(), "app.example.com", "203.0.113.10", CertModeDNS01, false); !errors.Is(err, ErrDNS01RequiresManaged) {
		t.Fatalf("expected ErrDNS01RequiresManaged, got %v", err)
	}
	if _, _, err := SyncCustomDomain(context.Background(), "app.example.com", "203.0.113.10", CertModeOrigin, false); !errors.Is(err, ErrOriginCertRequired) {
		t.Fatalf("expected ErrOriginCertRequired, got %v", err)
	}
	if _, _, err := SyncCustomDomain(context.Background(), "app.example.com", "203.0.113.10", "bogus", false); !errors.Is(err, ErrInvalidCertMode) {
		t.Fatalf("expected ErrInvalidCertMode, got %v", err)
	}
}

func TestValidateOriginCertificate(t *testing.T) {
	certPEM, keyPEM := testCertificate(t, "app.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err := ValidateOriginCertificate(certPEM, keyPEM, "app.example.com"); err != nil {
		t.Fatalf("ValidateOriginCertificate() error = %v", err)
	}
	if err := ValidateOriginCertificate(certPEM, keyPEM, "other.example.com"); err == nil {
		t.Fatalf("expected hostname mismatch error")
	}
	expiredCert, expiredKey := testCertificate(t, "app.example.com", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	if err := ValidateOriginCertificate(expiredCert, expiredKey, "app.example.com"); err == nil {
		t.Fatalf("expected expired certificate error")
	}
	badKey := "-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----\n"
	if err := ValidateOriginCertificate(certPEM, badKey, "app.example.com"); err == nil {
		t.Fatalf("expected invalid key error")
	}
}

func testCertificate(t *testing.T, host string, notBefore, notAfter time.Time) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return string(certPEM), string(keyPEM)
}
