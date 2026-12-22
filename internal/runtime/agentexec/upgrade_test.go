package agentexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	marker               *upgradeMarker
	readMarkerErr        error
	writeMarkerErr       error
	removeMarkerErr      error
	rollbackInstallErr   error
	rollbackManifestErr  error
	failInstallOnTarget  bool
	failManifestOnTarget bool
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

func (f *fakeUpgradeOps) ReadUpgradeMarker(context.Context) (*upgradeMarker, error) {
	f.record("read_marker")
	if f.readMarkerErr != nil {
		return nil, f.readMarkerErr
	}
	if f.marker == nil {
		return nil, nil
	}
	copy := *f.marker
	return &copy, nil
}

func (f *fakeUpgradeOps) WriteUpgradeMarker(_ context.Context, marker *upgradeMarker) error {
	f.record("write_marker")
	if f.writeMarkerErr != nil {
		return f.writeMarkerErr
	}
	if marker != nil {
		copy := *marker
		f.marker = &copy
	}
	return nil
}

func (f *fakeUpgradeOps) RemoveUpgradeMarker(context.Context) error {
	f.record("remove_marker")
	if f.removeMarkerErr != nil {
		return f.removeMarkerErr
	}
	f.marker = nil
	return nil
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

func assertCallNames(t *testing.T, calls []upgradeCall, want []string) {
	t.Helper()
	if len(calls) != len(want) {
		t.Fatalf("unexpected calls: %+v, want names %v", calls, want)
	}
	for i, name := range want {
		if calls[i].name != name {
			t.Fatalf("call %d = %s, want %s (%+v)", i, calls[i].name, name, calls)
		}
	}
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
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure", "write_marker", "install", "manifest", "activate", "remove_marker"})
	if ops.calls[2].image != targetImage || ops.calls[2].archive != "/tmp/tools.tar" {
		t.Fatalf("unexpected ensure call: %+v", ops.calls[2])
	}
	if ops.calls[4].image != targetImage || ops.calls[5].image != targetImage {
		t.Fatalf("install/manifest did not use target image: %+v", ops.calls)
	}
	if ops.marker != nil {
		t.Fatalf("upgrade marker was not cleared: %+v", ops.marker)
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
	assertCallNames(t, ops.calls, []string{"read_marker", "verify"})
	if ops.marker != nil {
		t.Fatal("unhealthy agent must not leave an upgrade marker")
	}

	ops = &fakeUpgradeOps{ensureErr: errors.New("pull failed")}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops); err == nil {
		t.Fatal("expected image preparation failure")
	}
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure"})

	ops = &fakeUpgradeOps{writeMarkerErr: errors.New("disk full")}
	if err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops); err == nil {
		t.Fatal("expected marker write failure")
	}
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure", "write_marker"})
}

func TestUpgradeHostAgentResumesInterruptedUpgrade(t *testing.T) {
	host := fixtureUpgradeHost()
	oldImage := host.RuntimeProfile.ToolsImage
	target := "sha256:" + strings.Repeat("b", 64)
	ops := &fakeUpgradeOps{
		marker: &upgradeMarker{Version: 1, HostID: host.ID, PreviousToolsImage: oldImage, TargetToolsImage: target},
		// Simulates an interruption after the old container was removed or
		// replaced: normal healthy-agent verification would fail here.
		verifyErr: errors.New("rootless backup agent is not installed"),
	}
	var activated string
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{
		TargetToolsImage: target,
		Activate: func(profile *domain.HostRuntimeProfile) error {
			ops.record("activate", profile.ToolsImage)
			activated = profile.ToolsImage
			return nil
		},
	}, ops)
	if err != nil {
		t.Fatalf("resume upgrade failed: %v", err)
	}
	assertCallNames(t, ops.calls, []string{"read_marker", "ensure", "install", "manifest", "activate", "remove_marker"})
	if activated != target {
		t.Fatalf("resume did not activate target: %q", activated)
	}
	if ops.calls[2].image != target || ops.calls[3].image != target {
		t.Fatalf("resume did not install target/manifest: %+v", ops.calls)
	}
	if ops.marker != nil {
		t.Fatalf("resume did not clear upgrade marker: %+v", ops.marker)
	}
}

func TestUpgradeHostAgentRejectsIncompatibleMarker(t *testing.T) {
	host := fixtureUpgradeHost()
	oldImage := host.RuntimeProfile.ToolsImage
	target := "sha256:" + strings.Repeat("b", 64)
	otherTarget := "sha256:" + strings.Repeat("c", 64)
	ops := &fakeUpgradeOps{
		marker: &upgradeMarker{Version: 1, HostID: host.ID, PreviousToolsImage: oldImage, TargetToolsImage: otherTarget},
	}
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops)
	if err == nil || !strings.Contains(err.Error(), "incompatible interrupted") {
		t.Fatalf("expected incompatible marker error, got %v", err)
	}
	assertCallNames(t, ops.calls, []string{"read_marker"})
	if ops.marker == nil || ops.marker.TargetToolsImage != otherTarget {
		t.Fatal("incompatible marker should be left intact for inspection")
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
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure", "write_marker", "install", "install", "manifest", "remove_marker"})
	if ops.calls[4].image != target || ops.calls[5].image != oldImage || ops.calls[6].image != oldImage {
		t.Fatalf("unexpected rollback sequence: %+v", ops.calls)
	}
	if ops.marker != nil {
		t.Fatalf("successful rollback should clear marker: %+v", ops.marker)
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
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure", "write_marker", "install", "manifest", "install", "manifest", "remove_marker"})
	if ops.calls[6].image != oldImage || ops.calls[7].image != oldImage {
		t.Fatalf("manifest failure did not restore old agent: %+v", ops.calls)
	}
	if ops.marker != nil {
		t.Fatal("manifest rollback should clear marker")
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
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure", "write_marker", "install", "manifest", "activate", "install", "manifest", "remove_marker"})
	if ops.calls[7].image != oldImage || ops.calls[8].image != oldImage {
		t.Fatalf("activation failure did not restore old agent: %+v", ops.calls)
	}
	if ops.marker != nil {
		t.Fatal("activation rollback should clear marker")
	}

	// Even if a caller mutates its host profile before reporting an activation
	// failure, rollback must still restore the recorded previous profile.
	ops = &fakeUpgradeOps{}
	err = upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{
		TargetToolsImage: target,
		Activate: func(profile *domain.HostRuntimeProfile) error {
			ops.record("activate", target)
			host.RuntimeProfile = profile
			return errors.New("commit failed after host mutation")
		},
	}, ops)
	if err == nil || !strings.Contains(err.Error(), "restored previous backup agent") {
		t.Fatalf("expected rollback after mutated host activation failure, got %v", err)
	}
	if len(ops.calls) < 3 {
		t.Fatalf("missing rollback calls: %+v", ops.calls)
	}
	rollbackInstall := ops.calls[len(ops.calls)-3]
	rollbackManifest := ops.calls[len(ops.calls)-2]
	if rollbackInstall.name != "install" || rollbackInstall.image != oldImage || rollbackManifest.name != "manifest" || rollbackManifest.image != oldImage {
		t.Fatalf("rollback used mutated host instead of old profile: %+v", ops.calls)
	}
}

func TestUpgradeHostAgentReportsRollbackFailure(t *testing.T) {
	host := fixtureUpgradeHost()
	oldImage := host.RuntimeProfile.ToolsImage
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
	if ops.marker == nil || ops.marker.TargetToolsImage != target || ops.marker.PreviousToolsImage != oldImage {
		t.Fatalf("failed rollback should retain marker for retry: %+v", ops.marker)
	}
}

func TestUpgradeHostAgentKeepsMarkerWhenPostCommitCleanupFails(t *testing.T) {
	host := fixtureUpgradeHost()
	target := "sha256:" + strings.Repeat("b", 64)
	ops := &fakeUpgradeOps{removeMarkerErr: errors.New("read-only filesystem")}
	err := upgradeHostAgent(context.Background(), host, fixtureUpgradeConfig(), UpgradeHostAgentOptions{TargetToolsImage: target}, ops)
	if err == nil || !strings.Contains(err.Error(), "failed to clear agent upgrade state") {
		t.Fatalf("expected marker cleanup error, got %v", err)
	}
	assertCallNames(t, ops.calls, []string{"read_marker", "verify", "ensure", "write_marker", "install", "manifest", "remove_marker"})
	if ops.marker == nil {
		t.Fatal("marker should remain when cleanup fails")
	}
}

func TestRootlessUpgradeMarkerRoundTrip(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	runtimeDir := fmt.Sprintf("/run/user/%d", uid)
	profile := domain.HostRuntimeProfile{
		Version:      1,
		Kind:         "rootless",
		OwnerUser:    "fixture",
		OwnerUID:     uid,
		OwnerGID:     os.Getegid(),
		HomeDir:      "/tmp",
		RuntimeDir:   runtimeDir,
		DockerBinary: filepath.Join(root, "docker"),
		DockerSocket: runtimeDir + "/docker.sock",
		InstanceRoot: filepath.Join(root, "instances"),
		ConfigRoot:   filepath.Join(root, "config"),
		StateRoot:    filepath.Join(root, "state"),
		ToolsImage:   "sha256:" + strings.Repeat("a", 64),
	}
	host := &domain.Host{ID: "marker-host", AccessMode: domain.AccessModeLocal, RuntimeProfile: &profile}
	if err := os.MkdirAll(profile.ConfigRoot, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	missing, err := r.readUpgradeMarker(ctx)
	if err != nil || missing != nil {
		t.Fatalf("expected absent marker, got %+v err=%v", missing, err)
	}
	marker := &upgradeMarker{
		Version:            1,
		HostID:             host.ID,
		PreviousToolsImage: "sha256:" + strings.Repeat("a", 64),
		TargetToolsImage:   "sha256:" + strings.Repeat("b", 64),
	}
	if err := r.writeUpgradeMarker(ctx, marker); err != nil {
		t.Fatal(err)
	}
	loaded, err := r.readUpgradeMarker(ctx)
	if err != nil || loaded == nil || *loaded != *marker {
		t.Fatalf("marker round trip failed: %+v err=%v", loaded, err)
	}
	if err := ClearHostAgentUpgradeMarker(ctx, host); err != nil {
		t.Fatal(err)
	}
	missing, err = r.readUpgradeMarker(ctx)
	if err != nil || missing != nil {
		t.Fatalf("expected removed marker, got %+v err=%v", missing, err)
	}
}
