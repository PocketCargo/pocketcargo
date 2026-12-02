package instanceruntime

import (
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestHostLayoutDoesNotUseControllerPaths(t *testing.T) {
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", "/controller/instances")
	host := &domain.Host{RuntimeProfile: &domain.HostRuntimeProfile{Version: 1, Kind: "rootless", OwnerUser: "ops", OwnerUID: 1001, OwnerGID: 1001, HomeDir: "/home/ops", RuntimeDir: "/run/user/1001", DockerSocket: "/run/user/1001/docker.sock", DockerBinary: "/home/ops/bin/docker", InstanceRoot: "/home/ops/pc/instances", ConfigRoot: "/home/ops/pc/config", StateRoot: "/home/ops/pc/state"}}
	layout, err := LayoutForHost(host)
	if err != nil {
		t.Fatal(err)
	}
	p := layout.ForPointers("instance", "v2", "g3", "s4")
	if p.DBPath != "/home/ops/pc/instances/instance/generations/g3/data.db" || p.StorageDir != "/home/ops/pc/instances/instance/snapshots/s4/storage" || p.HooksDir != "/home/ops/pc/instances/instance/versions/v2/pb_hooks" {
		t.Fatalf("incorrect paths: %+v", p)
	}
	legacy, err := LayoutForHost(&domain.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Root != "/controller/instances" {
		t.Fatal("legacy root changed")
	}
	host.RuntimeProfile.Version = 99
	if _, err := LayoutForHost(host); err == nil {
		t.Fatal("unsupported profile silently fell back to controller paths")
	}
}
