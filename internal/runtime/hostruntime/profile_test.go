package hostruntime

import (
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestProfileRejectsUnsafeIdentityAndEndpoint(t *testing.T) {
	base := domain.HostRuntimeProfile{Version: 1, Kind: Rootless, OwnerUser: "ops", OwnerUID: 1001, OwnerGID: 1001, HomeDir: "/home/ops", RuntimeDir: "/run/user/1001", DockerSocket: "/run/user/1001/docker.sock", DockerBinary: "/home/ops/bin/docker", InstanceRoot: "/home/ops/instances", ConfigRoot: "/home/ops/config", StateRoot: "/home/ops/state"}
	if err := Validate(&base); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		change func(*domain.HostRuntimeProfile)
	}{
		{"root", func(p *domain.HostRuntimeProfile) { p.OwnerUID = 0 }},
		{"other socket", func(p *domain.HostRuntimeProfile) { p.DockerSocket = "/run/user/1002/docker.sock" }},
		{"rootful", func(p *domain.HostRuntimeProfile) { p.DockerSocket = "/var/run/docker.sock" }},
		{"relative root", func(p *domain.HostRuntimeProfile) { p.InstanceRoot = "instances" }},
		{"root mount", func(p *domain.HostRuntimeProfile) { p.InstanceRoot = "/" }},
		{"home mount", func(p *domain.HostRuntimeProfile) { p.InstanceRoot = p.HomeDir }},
		{"config home exposure", func(p *domain.HostRuntimeProfile) { p.ConfigRoot = p.HomeDir }},
		{"agent ssh exposure", func(p *domain.HostRuntimeProfile) { p.ConfigRoot = p.HomeDir + "/.ssh" }},
		{"agent state overlap", func(p *domain.HostRuntimeProfile) { p.StateRoot = p.ConfigRoot + "/state" }},
		{"config exposure", func(p *domain.HostRuntimeProfile) { p.ConfigRoot = p.InstanceRoot + "/config" }},
		{"mount delimiter", func(p *domain.HostRuntimeProfile) { p.InstanceRoot = "/home/ops/instances,readonly" }},
		{"future version", func(p *domain.HostRuntimeProfile) { p.Version = 99 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.change(&p)
			if err := Validate(&p); err == nil {
				t.Fatal("accepted invalid profile")
			}
		})
	}
	host := &domain.Host{AccessMode: domain.AccessModeSSH, SSHUser: "other", RuntimeProfile: &base}
	if _, err := New(host); err == nil {
		t.Fatal("accepted SSH account different from runtime owner")
	}
}
