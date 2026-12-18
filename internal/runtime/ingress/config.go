// Package ingress manages the host-side Traefik reverse proxy and the routing
// metadata attached to managed instance containers.
package ingress

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

const (
	CertModeAuto   = "auto"
	CertModeHTTP01 = "http01"
	CertModeDNS01  = "dns01"
	CertModeOrigin = "origin"

	ResolverDNS01  = "pocketcargo-dns01"
	ResolverHTTP01 = "pocketcargo-http01"

	ContainerNetworkLabel = "pc.ingress_hash"
	TraefikContainerName  = "pc-traefik"
	TraefikRuntimeLabel   = "pc.runtime=ingress"
)

var (
	domainPattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	networkPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	resourceID     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$`)
)

type Config struct {
	Enabled         bool
	BaseDomain      string
	ACMEEmail       string
	TraefikImage    string
	Network         string
	CloudflareToken string
}

func FromSettings() Config {
	image := strings.TrimSpace(settings.Get(settings.KeyIngressTraefikImage))
	if image == "" {
		image = "traefik:v3.6"
	}
	network := strings.TrimSpace(settings.Get(settings.KeyIngressNetwork))
	if network == "" {
		network = "pc-public"
	}
	return Config{
		Enabled:         settings.Bool(settings.KeyIngressEnabled),
		BaseDomain:      NormalizeDomain(settings.Get(settings.KeyIngressBaseDomain)),
		ACMEEmail:       strings.TrimSpace(settings.Get(settings.KeyIngressACMEEmail)),
		TraefikImage:    image,
		Network:         network,
		CloudflareToken: strings.TrimSpace(settings.Get(settings.KeyDNSCloudflareToken)),
	}
}

func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.BaseDomain != "" && !domainPattern.MatchString(c.BaseDomain) {
		return fmt.Errorf("invalid ingress base domain %q", c.BaseDomain)
	}
	if !networkPattern.MatchString(c.Network) {
		return fmt.Errorf("invalid ingress Docker network %q", c.Network)
	}
	if strings.TrimSpace(c.TraefikImage) == "" || strings.ContainsAny(c.TraefikImage, " \t\r\n") {
		return errors.New("invalid Traefik image reference")
	}
	if strings.ContainsAny(c.ACMEEmail, "\r\n\x00") {
		return errors.New("invalid ACME email")
	}
	return nil
}

func NormalizeDomain(raw string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
}

func ValidDomain(domain string) bool {
	return domainPattern.MatchString(NormalizeDomain(domain))
}

type Route struct {
	Domain   string
	CertMode string
}

// RoutesForInstance returns the public domains for an instance and the
// certificate strategy selected for each one.
func RoutesForInstance(instance *domain.Instance) []Route {
	if instance == nil {
		return nil
	}
	cfg := FromSettings()
	if !cfg.Enabled {
		return nil
	}
	var routes []Route
	seen := map[string]bool{}
	add := func(raw, mode string) {
		domain := NormalizeDomain(raw)
		if domain == "" || seen[domain] || !domainPattern.MatchString(domain) {
			return
		}
		seen[domain] = true
		routes = append(routes, Route{Domain: domain, CertMode: mode})
	}
	if strings.TrimSpace(instance.DefaultDomain) != "" {
		add(instance.DefaultDomain, CertModeDNS01)
	}
	if strings.TrimSpace(instance.Domain) != "" {
		add(instance.Domain, ResolveCustomCertMode(instance))
	}
	return routes
}

func ResolveCustomCertMode(instance *domain.Instance) string {
	if instance == nil {
		return CertModeHTTP01
	}
	switch strings.ToLower(strings.TrimSpace(instance.DomainCertMode)) {
	case CertModeHTTP01:
		return CertModeHTTP01
	case CertModeDNS01:
		return CertModeDNS01
	case CertModeOrigin:
		return CertModeOrigin
	}
	if instance.DomainDNSManaged {
		return CertModeDNS01
	}
	if strings.TrimSpace(instance.DomainTLSCert) != "" && strings.TrimSpace(instance.DomainTLSKey) != "" {
		return CertModeOrigin
	}
	return CertModeHTTP01
}

type ContainerOptions struct {
	Network string
	Labels  map[string]string
	Hash    string
}

// OptionsForInstance builds the Docker network and Traefik labels for an
// instance carrying one or more domains.
func OptionsForInstance(instance *domain.Instance) (ContainerOptions, error) {
	routes := RoutesForInstance(instance)
	if len(routes) == 0 {
		return ContainerOptions{}, nil
	}
	cfg := FromSettings()
	if err := cfg.Validate(); err != nil {
		return ContainerOptions{}, err
	}
	if !resourceID.MatchString(strings.TrimSpace(instance.ID)) {
		return ContainerOptions{}, errors.New("invalid instance ID for ingress")
	}
	service := "pc-" + strings.ToLower(strings.TrimSpace(instance.ID))
	labels := map[string]string{
		"traefik.enable":         "true",
		"traefik.docker.network": cfg.Network,
		"traefik.http.services." + service + ".loadbalancer.server.port": "8090",
	}
	redirect := service + "-redirect"
	labels["traefik.http.middlewares."+redirect+".redirectscheme.scheme"] = "https"
	for _, route := range routes {
		sum := sha256.Sum256([]byte(route.Domain))
		base := service + "-" + hex.EncodeToString(sum[:4])
		rule := "Host(`" + route.Domain + "`)"
		web := base + "-web"
		secure := base + "-secure"
		labels["traefik.http.routers."+web+".rule"] = rule
		labels["traefik.http.routers."+web+".entrypoints"] = "web"
		labels["traefik.http.routers."+web+".middlewares"] = redirect
		labels["traefik.http.routers."+web+".service"] = service
		labels["traefik.http.routers."+secure+".rule"] = rule
		labels["traefik.http.routers."+secure+".entrypoints"] = "websecure"
		labels["traefik.http.routers."+secure+".tls"] = "true"
		labels["traefik.http.routers."+secure+".service"] = service
		switch route.CertMode {
		case CertModeDNS01:
			labels["traefik.http.routers."+secure+".tls.certresolver"] = ResolverDNS01
		case CertModeHTTP01:
			labels["traefik.http.routers."+secure+".tls.certresolver"] = ResolverHTTP01
		case CertModeOrigin:
			// Use the uploaded certificate from Traefik's TLS store.
		}
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	hashInput := strings.Builder{}
	hashInput.WriteString(cfg.Network)
	hashInput.WriteByte('\n')
	for _, key := range keys {
		hashInput.WriteString(key)
		hashInput.WriteByte('=')
		hashInput.WriteString(labels[key])
		hashInput.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(hashInput.String()))
	hash := hex.EncodeToString(sum[:8])
	labels[ContainerNetworkLabel] = hash
	return ContainerOptions{Network: cfg.Network, Labels: labels, Hash: hash}, nil
}

func ConfigHash(cfg Config) string {
	h := sha256.New()
	h.Write([]byte(cfg.TraefikImage))
	h.Write([]byte{0})
	h.Write([]byte(cfg.Network))
	h.Write([]byte{0})
	h.Write([]byte(cfg.ACMEEmail))
	h.Write([]byte{0})
	h.Write([]byte(cfg.BaseDomain))
	h.Write([]byte{0})
	if cfg.CloudflareToken != "" {
		tokenHash := sha256.Sum256([]byte(cfg.CloudflareToken))
		h.Write(tokenHash[:])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func ContainerHash(labels map[string]string) string {
	return labels[ContainerNetworkLabel]
}
