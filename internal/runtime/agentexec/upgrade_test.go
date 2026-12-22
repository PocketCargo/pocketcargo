package agentexec

import (
	"context"
	"errors"
	"strings"
	"testing"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

type upgradeCall struct {
	name     string
	image    string
	archive  string
	activate string
}

type fakeUpgradeOps struct {
	calls                []upgradeCall
	verifyErr            error
	ensureErr            error
	installErr           error
	manifestErr          error
	rollbackInstallErr   error
	rollbackManifestErr  error
	failInstallOnTarget  bool
	failManifestOnTarget bool
	currentProfile       *domain.HostRuntimeProfile
}

func (f *fakeUpgradeOps) record(name string, extra ...string) {
	call := upgradeCall{name: name}
	if len(extra) > 0 {
		call.image = extra[0]
	}
	if len(extra) > 1 {
		call.archive = extra[1]
	}
	f.calls = append(f.calls, call)
}

func (f *fakeUpgradeOps) VerifyCurrent(context.Context) error {
	f.record("verify")
	return f.verifyErr
}

func (f *fakeUpgradeOps) EnsureToolsImage(_ context.Context, image, archive string) error {
	f.record("ensure", image, archive)
	return f.ensureErr
}

func (f *fakeUpgradeOps) Install(_ context.Context, host *domain.Host, _ corecfg.BackupRuntimeConfig) error {
	image := ""
	if host != nil && host.RuntimeProfile != nil {
		image = host.RuntimeProfile.ToolsImage
	}
	f.record("install", image)
	if f.rollbackInstallErr != nil && image == "sha256:"+strings.Repeat("a", 64) {
		return f.rollbackInstallErr
	}
	if f.failInstallOnTarget && image == "sha256:"+strings.Repeat("b", 64) {
		return f.installErr
	}
	return nil
}

func (f *fakeUpgradeOps) WriteRuntimeManifest(_ context.Context, profile *domain.HostRuntimeProfile) error {
	image := ""
	if profile != nil {
		image = profile.ToolsImage
	}
	f.record("manifest", image)
	if f.rollbackManifestErr != nil && image == "sha256:"+strings.Repeat("a", 64) {
		return f.rollbackManifestErr
	}
	if f.failManifestOnTarget && image == "sha256:"+strings.Repeat("b", 64) {
		return f.manifestErr
	}
	return nil
}

func fixtureUpgradeHost() *domain.Host {
	return &domain.Host{
		ID: "host-upgrade-fixture",
		RuntimeProfile: &domain.HostRuntimeProfile{
			Version:      1,
			Kind:         "rootless",
			OwnerUser:    "pcops",
			OwnerUID:     1000,
			OwnerGID:     1000,
			HomeDir:      "/home/pcops",
			RuntimeDir:   "/run/user/1000",
			DockerBinary: "/home/pcops/bin/docker",
			DockerSocket: "/run/user/1000/docker.sock",
			InstanceRoot: "/home/pcops/instances",
			ConfigRoot:   "/home/pcops/config",
			StateRoot:    "/home/pcops/state",
			ToolsImage:   "sha256:" + strings.Repeat("a", 64),
		},
	}
}

func fixtureUpgradeConfig() corecfg.BackupRuntimeConfig {
	return corecfg.BackupRuntimeConfig{AdminURL: "https://fixture.invalid", HMACSecret: "fixture-only-secret"}
}

func TestUpgradeHostAgentSuccess(t *testing.T) {
	host := fixtureUpgradeHost()
	oldImage := host.RuntimeProfile.ToolsImage
	targetImage := "ghcr.io/pocketcargo/pocketcargo-tools@sha256:" + strings.Repeat("b", 64)
	ops := &fakeUpgradeOps{}
	var activated *domain.HostRuntimeProfile
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{
		TargetToolsImage: targetImage,
		ToolsArchivePath: "/tmp/tools.tar",
		Activate: func(profile *domain.HostRuntimeProfile) error {
			ops.record("activate", profile.ToolsImage)
			copy := *profile
			activated = &copy
			return nil
		},
	}, ops)
	if err != nil {
		t.Fatalf("upgrade failed: %v", err)
	}
	if activated == nil || activated.ToolsImage != targetImage {
		t.Fatalf("activation did not receive target profile: %+v", activated)
	}
	want := []string{"verify", "ensure", "install", "manifest", "activate"}
	if len(ops.calls) != len(want) {
		t.Fatalf("unexpected calls: %+v", ops.calls)
	}
	for i, name := range want {
		if ops.calls[i].name != name {
			t.Fatalf("call %d = %s, want %s (%+v)", i, ops.calls[i].name, name, ops.calls)
		}
	}
	if ops.calls[1].image != targetImage || ops.calls[1].archive != "/tmp/tools.tar" {
		t.Fatalf("unexpected ensure call: %+v", ops.calls[1])
	}
	if ops.calls[2].image != targetImage || ops.calls[3].image != targetImage {
		t.Fatalf("install/manifest did not use target image: %+v", ops.calls)
	}
	if oldImage == targetImage {
		t.Fatal("test fixture images must differ")
	}
}

func TestUpgradeHostAgentRejectsInvalidOrSameTarget(t *testing.T) {
	host := fixtureUpgradeHost()
	ops := &fakeUpgradeOps{}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: "example:latest"}, ops); err == nil {
		t.Fatal("expected mutable image rejection")
	}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: host.RuntimeProfile.ToolsImage}, ops); err == nil {
		t.Fatal("expected same-image rejection")
	}
	if len(ops.calls) != 0 {
		t.Fatalf("unexpected host operations: %+v", ops.calls)
	}
}

func TestUpgradeHostAgentStopsBeforeMutation(t *testing.T) {
	target := "sha256:" + strings.Repeat("b", 64)
	host := fixtureUpgradeHost()
	ops := &fakeUpgradeOps{verifyErr: errors.New("agent down")}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops); err == nil {
		t.Fatal("expected unhealthy agent failure")
	}
	if len(ops.calls) != 1 || ops.calls[0].name != "verify" {
		t.Fatalf("unexpected calls after unhealthy agent: %+v", ops.calls)
	}

	ops = &fakeUpgradeOps{ensureErr: errors.New("pull failed")}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops); err == nil {
		t.Fatal("expected image preparation failure")
	}
	if len(ops.calls) != 2 || ops.calls[0].name != "verify" || ops.calls[1].name != "ensure" {
		t.Fatalf("unexpected calls after image failure: %+v", ops.calls)
	}
}

func TestUpgradeHostAgentRollsBackOnInstallFailure(t *testing.T) {
	host := fixtureUpgradeHost()
	oldImage := host.RuntimeProfile.ToolsImage
	target := "sha256:" + strings.Repeat("b", 64)
	ops := &fakeUpgradeOps{failInstallOnTarget: true, installErr: errors.New("new container failed")}
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops)
	if err == nil || !strings.Contains(err.Error(), "restored previous backup agent") {
		t.Fatalf("expected restored error, got %v", err)
	}
	// verify, ensure, install(target), rollback install(old), rollback manifest(old)
	if len(ops.calls) != 5 {
		t.Fatalf("unexpected rollback calls: %+v", ops.calls)
	}
	if ops.calls[2].image != target || ops.calls[3].name != "install" || ops.calls[3].image != oldImage || ops.calls[4].name != "manifest" || ops.calls[4].image != oldImage {
		t.Fatalf("unexpected rollback sequence: %+v", ops.calls)
	}
}

func TestUpgradeHostAgentRollsBackOnManifestAndActivateFailure(t *testing.T) {
	target := "sha256:" + strings.Repeat("b", 64)
	oldImage := "sha256:" + strings.Repeat("a", 64)
	host := fixtureUpgradeHost()
	ops := &fakeUpgradeOps{failManifestOnTarget: true, manifestErr: errors.New("manifest write failed")}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops); err == nil || !strings.Contains(err.Error(), "restored previous backup agent") {
		t.Fatalf("expected manifest rollback error, got %v", err)
	}
	if ops.calls[len(ops.calls)-2].name != "install" || ops.calls[len(ops.calls)-2].image != oldImage || ops.calls[len(ops.calls)-1].image != oldImage {
		t.Fatalf("manifest failure did not restore old agent: %+v", ops.calls)
	}

	ops = &fakeUpgradeOps{}
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{
		TargetToolsImage: target,
		Activate: func(*domain.HostRuntimeProfile) error {
			ops.record("activate", target)
			return errors.New("db save failed")
		},
	}, ops)
	if err == nil || !strings.Contains(err.Error(), "restored previous backup agent") {
		t.Fatalf("expected activation rollback error, got %v", err)
	}
	last := ops.calls[len(ops.calls)-2:]
	if last[0].name != "install" || last[0].image != oldImage || last[1].name != "manifest" || last[1].image != oldImage {
		t.Fatalf("activation failure did not restore old agent: %+v", ops.calls)
	}
}

func TestUpgradeHostAgentReportsRollbackFailure(t *testing.T) {
	host := fixtureUpgradeHost()
	target := "sha256:" + strings.Repeat("b", 64)
	ops := &fakeUpgradeOps{
		failInstallOnTarget: true,
		installErr:          errors.New("new container failed"),
		rollbackInstallErr:  errors.New("old image gone"),
		rollbackManifestErr: errors.New("manifest unwritable"),
	}
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops)
	if err == nil || !strings.Contains(err.Error(), "rollback failed") || !strings.Contains(err.Error(), "old image gone") || !strings.Contains(err.Error(), "manifest unwritable") {
		t.Fatalf("expected joined rollback failure, got %v", err)
	}
}
