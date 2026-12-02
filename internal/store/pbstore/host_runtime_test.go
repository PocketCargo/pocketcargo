package pbstore

import (
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestHostRuntimeProfileDecoding(t *testing.T) {
	collection := core.NewBaseCollection("hosts")
	collection.Fields.Add(&core.JSONField{Name: "runtime_profile"})
	record := core.NewRecord(collection)
	host := &domain.Host{RuntimeProfile: &domain.HostRuntimeProfile{Version: 99}}
	codec := newHostSecretCodec("")
	if err := applyHostRecord(host, record, codec); err != nil {
		t.Fatal(err)
	}
	if host.RuntimeProfile != nil {
		t.Fatal("legacy host acquired a runtime profile")
	}
	profile := &domain.HostRuntimeProfile{Version: 1, Kind: "rootless", OwnerUser: "ops", OwnerUID: 1001, DockerSocket: "/run/user/1001/docker.sock"}
	record.Set("runtime_profile", profile)
	if err := applyHostRecord(host, record, codec); err != nil {
		t.Fatal(err)
	}
	if host.RuntimeProfile == nil || host.RuntimeProfile.OwnerUID != 1001 || host.RuntimeProfile.DockerSocket != profile.DockerSocket {
		t.Fatal("profile did not round trip")
	}
	record.Set("runtime_profile", nil)
	if err := applyHostRecord(host, record, codec); err != nil {
		t.Fatal(err)
	}
	if host.RuntimeProfile != nil {
		t.Fatal("null profile retained previous runtime")
	}
	record.Set("runtime_profile", `{"version":"invalid"}`)
	if err := applyHostRecord(host, record, codec); err == nil {
		t.Fatal("invalid profile silently downgraded to legacy")
	}
}
