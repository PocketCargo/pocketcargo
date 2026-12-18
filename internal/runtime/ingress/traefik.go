package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

type traefikInspect struct {
	Config struct {
		Labels map[string]string
	}
	State struct {
		Running bool
	}
}

// PrepareInstance validates/prepares host ingress and returns the network and
// labels that must be attached to the instance container.
func PrepareInstance(ctx context.Context, host *domain.Host, instance *domain.Instance) (ContainerOptions, error) {
	routes := RoutesForInstance(instance)
	if len(routes) == 0 {
		if host != nil && host.RuntimeProfile != nil {
			_ = RemoveOriginCert(ctx, host, instance.ID)
		}
		return ContainerOptions{}, nil
	}
	if host == nil || host.RuntimeProfile == nil {
		return ContainerOptions{}, errors.New("domain ingress requires a rootless host runtime")
	}
	cfg := FromSettings()
	if !cfg.Enabled {
		return ContainerOptions{}, errors.New("instance ingress is disabled in settings")
	}
	if err := cfg.Validate(); err != nil {
		return ContainerOptions{}, err
	}
	originMode := false
	for _, route := range routes {
		if route.CertMode == CertModeOrigin {
			originMode = true
		}
	}
	if originMode {
		if err := WriteOriginCert(ctx, host, instance.ID, instance.DomainTLSCert, instance.DomainTLSKey); err != nil {
			return ContainerOptions{}, err
		}
	} else {
		if err := RemoveOriginCert(ctx, host, instance.ID); err != nil {
			return ContainerOptions{}, err
		}
	}
	if err := EnsureHost(ctx, host); err != nil {
		return ContainerOptions{}, err
	}
	return OptionsForInstance(instance)
}

// EnsureHost creates the shared rootless Docker network and starts or updates
// the Traefik container. The Traefik process runs in the rootless Docker
// daemon owned by the runtime account and reads container labels through the
// owner's Docker socket.
func EnsureHost(ctx context.Context, host *domain.Host) error {
	cfg := FromSettings()
	if !cfg.Enabled {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if host == nil || host.RuntimeProfile == nil {
		return errors.New("Traefik ingress requires a rootless host runtime")
	}
	runner, err := hostruntime.New(host)
	if err != nil {
		return err
	}
	profile := host.RuntimeProfile
	ingressDir := path.Join(profile.ConfigRoot, "ingress")
	certsDir := path.Join(ingressDir, "certs")
	dynamicDir := path.Join(ingressDir, "dynamic")
	for _, dir := range []string{ingressDir, certsDir, dynamicDir} {
		if err := validateIngressPath(profile, dir); err != nil {
			return err
		}
	}
	if _, err := runShell(ctx, runner, `set -eu; umask 077; for d in "$@"; do mkdir -p "$d"; test "$(readlink -f "$d")" = "$d"; chmod 700 "$d"; done`, ingressDir, certsDir, dynamicDir); err != nil {
		return fmt.Errorf("prepare ingress directories: %w", err)
	}
	if _, err := runShell(ctx, runner, `set -eu; umask 077; for f in "$1/acme-dns01.json" "$1/acme-http01.json"; do test -f "$f" || : >"$f"; chmod 600 "$f"; done`, ingressDir); err != nil {
		return fmt.Errorf("prepare ACME storage: %w", err)
	}

	tokenPath := path.Join(ingressDir, "cloudflare_token")
	if cfg.CloudflareToken != "" {
		if err := writeIngressFile(ctx, runner, tokenPath, []byte(cfg.CloudflareToken+"\n"), "600"); err != nil {
			return fmt.Errorf("write Cloudflare DNS token: %w", err)
		}
	} else if _, err := runner.Run(ctx, hostruntime.Command{Program: "/bin/rm", Args: []string{"-f", "--", tokenPath}}); err != nil {
		return fmt.Errorf("remove Cloudflare DNS token: %w", err)
	}

	hash := ConfigHash(cfg)
	inspectResult, inspectErr := runner.Docker(ctx, "container", "inspect", "--format", "{{json .}}", TraefikContainerName)
	if inspectErr == nil {
		var info traefikInspect
		if json.Unmarshal(inspectResult.Stdout, &info) == nil &&
			info.Config.Labels["pc.runtime"] == "ingress" &&
			info.Config.Labels["pc.ingress_config"] == hash {
			if info.State.Running {
				return nil
			}
			if _, err := runner.Docker(ctx, "start", TraefikContainerName); err != nil {
				return fmt.Errorf("start Traefik: %w", err)
			}
			return nil
		}
		if _, err := runner.Docker(ctx, "rm", "-f", TraefikContainerName); err != nil {
			return fmt.Errorf("replace Traefik container: %w", err)
		}
	}

	if _, err := runner.Docker(ctx, "network", "inspect", cfg.Network); err != nil {
		if result, createErr := runner.Docker(ctx, "network", "create", cfg.Network); createErr != nil {
			return fmt.Errorf("create ingress network %s: %w (%s)", cfg.Network, createErr, strings.TrimSpace(string(result.Stderr)))
		}
	}

	args := []string{
		"run", "-d", "--name", TraefikContainerName,
		"--restart", "unless-stopped",
		"--label", "pc.runtime=ingress",
		"--label", "pc.ingress_config=" + hash,
		"--network", cfg.Network,
		"-p", "80:80",
		"-p", "443:443",
		"-v", profile.DockerSocket + ":/var/run/docker.sock:ro",
		"-v", ingressDir + ":/ingress",
	}
	if cfg.CloudflareToken != "" {
		args = append(args,
			"-e", "CF_DNS_API_TOKEN_FILE=/ingress/cloudflare_token",
			"-e", "CF_ZONE_API_TOKEN_FILE=/ingress/cloudflare_token",
		)
	}
	args = append(args,
		cfg.TraefikImage,
		"--log.level=INFO",
		"--providers.docker=true",
		"--providers.docker.endpoint=unix:///var/run/docker.sock",
		"--providers.docker.exposedbydefault=false",
		"--providers.docker.network="+cfg.Network,
		"--providers.file.directory=/ingress/dynamic",
		"--providers.file.watch=true",
		"--entrypoints.web.address=:80",
		"--entrypoints.websecure.address=:443",
		"--certificatesresolvers."+ResolverHTTP01+".acme.storage=/ingress/acme-http01.json",
		"--certificatesresolvers."+ResolverHTTP01+".acme.httpchallenge.entrypoint=web",
	)
	if cfg.ACMEEmail != "" {
		args = append(args,
			"--certificatesresolvers."+ResolverHTTP01+".acme.email="+cfg.ACMEEmail,
		)
	}
	if cfg.CloudflareToken != "" {
		args = append(args,
			"--certificatesresolvers."+ResolverDNS01+".acme.storage=/ingress/acme-dns01.json",
			"--certificatesresolvers."+ResolverDNS01+".acme.dnschallenge.provider=cloudflare",
		)
		if cfg.ACMEEmail != "" {
			args = append(args,
				"--certificatesresolvers."+ResolverDNS01+".acme.email="+cfg.ACMEEmail,
			)
		}
	}
	result, err := runner.Docker(ctx, args...)
	if err != nil {
		return fmt.Errorf("start Traefik: %w (%s)", err, strings.TrimSpace(string(result.Stderr)))
	}
	return nil
}

func WriteOriginCert(ctx context.Context, host *domain.Host, instanceID, certPEM, keyPEM string) error {
	if host == nil || host.RuntimeProfile == nil {
		return errors.New("origin certificates require a rootless host runtime")
	}
	if !resourceID.MatchString(strings.TrimSpace(instanceID)) {
		return errors.New("invalid instance ID for origin certificate")
	}
	if strings.TrimSpace(certPEM) == "" || strings.TrimSpace(keyPEM) == "" {
		return errors.New("origin certificate and key are required")
	}
	if err := ValidateOriginCertificate(certPEM, keyPEM, ""); err != nil {
		return err
	}
	runner, err := hostruntime.New(host)
	if err != nil {
		return err
	}
	profile := host.RuntimeProfile
	ingressDir := path.Join(profile.ConfigRoot, "ingress")
	certsDir := path.Join(ingressDir, "certs")
	dynamicDir := path.Join(ingressDir, "dynamic")
	for _, dir := range []string{ingressDir, certsDir, dynamicDir} {
		if err := validateIngressPath(profile, dir); err != nil {
			return err
		}
	}
	if _, err := runShell(ctx, runner, `set -eu; umask 077; for d in "$@"; do mkdir -p "$d"; test "$(readlink -f "$d")" = "$d"; chmod 700 "$d"; done`, ingressDir, certsDir, dynamicDir); err != nil {
		return err
	}
	certPath := path.Join(certsDir, instanceID+".crt")
	keyPath := path.Join(certsDir, instanceID+".key")
	if err := writeIngressFile(ctx, runner, certPath, []byte(strings.TrimSpace(certPEM)+"\n"), "600"); err != nil {
		return err
	}
	if err := writeIngressFile(ctx, runner, keyPath, []byte(strings.TrimSpace(keyPEM)+"\n"), "600"); err != nil {
		return err
	}
	yaml := fmt.Sprintf("tls:\n  certificates:\n    - certFile: /ingress/certs/%s.crt\n      keyFile: /ingress/certs/%s.key\n", instanceID, instanceID)
	dynamicPath := path.Join(dynamicDir, instanceID+".yml")
	return writeIngressFile(ctx, runner, dynamicPath, []byte(yaml), "600")
}

func RemoveOriginCert(ctx context.Context, host *domain.Host, instanceID string) error {
	if host == nil || host.RuntimeProfile == nil || strings.TrimSpace(instanceID) == "" {
		return nil
	}
	if !resourceID.MatchString(strings.TrimSpace(instanceID)) {
		return errors.New("invalid instance ID for origin certificate")
	}
	profile := host.RuntimeProfile
	ingressDir := path.Join(profile.ConfigRoot, "ingress")
	for _, dir := range []string{ingressDir, path.Join(ingressDir, "certs"), path.Join(ingressDir, "dynamic")} {
		if err := validateIngressPath(profile, dir); err != nil {
			return err
		}
	}
	runner, err := hostruntime.New(host)
	if err != nil {
		return err
	}
	certPath := path.Join(ingressDir, "certs", instanceID+".crt")
	keyPath := path.Join(ingressDir, "certs", instanceID+".key")
	dynamicPath := path.Join(ingressDir, "dynamic", instanceID+".yml")
	_, err = runner.Run(ctx, hostruntime.Command{Program: "/bin/rm", Args: []string{"-f", "--", certPath, keyPath, dynamicPath}})
	return err
}

func validateIngressPath(profile *domain.HostRuntimeProfile, target string) error {
	root := path.Join(profile.ConfigRoot, "ingress")
	if target != root && !strings.HasPrefix(target, root+"/") {
		return errors.New("ingress path escapes the host configuration root")
	}
	if path.Clean(target) != target || strings.ContainsAny(target, "\x00\r\n") {
		return errors.New("invalid ingress path")
	}
	return nil
}

func writeIngressFile(ctx context.Context, runner *hostruntime.Runner, target string, data []byte, mode string) error {
	script := `set -eu; umask 077; target=$1; mode=$2; parent=$(dirname "$target"); mkdir -p "$parent"; test "$(readlink -f "$parent")" = "$parent"; tmp=$(mktemp "$parent/.pc-ingress-XXXXXXXX"); trap 'rm -f "$tmp"' EXIT; cat >"$tmp"; chmod "$mode" "$tmp"; mv -f "$tmp" "$target"`
	_, err := runner.Run(ctx, hostruntime.Command{
		Program: "/bin/sh",
		Args:    []string{"-c", script, "pc-ingress-file", target, mode},
		Stdin:   bytes.NewReader(data),
		Timeout: 30 * time.Second,
	})
	return err
}

func runShell(ctx context.Context, runner *hostruntime.Runner, script string, args ...string) (hostruntime.Result, error) {
	argv := append([]string{"-c", script, "pc-ingress"}, args...)
	return runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: argv, Timeout: 30 * time.Second})
}
