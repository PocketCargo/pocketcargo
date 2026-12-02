package hostruntime

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestRunnerUsesExplicitSocketAndLiteralArguments(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("rootless runtime requires ordinary user")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "docker")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\"\nprintf 'HOME=%s\\nXDG=%s\\nHOST=%s\\nCONTEXT=%s\\n' \"$HOME\" \"$XDG_RUNTIME_DIR\" \"${DOCKER_HOST-}\" \"${DOCKER_CONTEXT-}\"\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	t.Setenv("DOCKER_CONTEXT", "unexpected")
	uid := os.Geteuid()
	runtimeDir := "/run/user/" + strconv.Itoa(uid)
	profile := &domain.HostRuntimeProfile{Version: 1, Kind: Rootless, OwnerUser: "test-owner", OwnerUID: uid, OwnerGID: os.Getegid(), HomeDir: dir, RuntimeDir: runtimeDir, DockerBinary: binary, DockerSocket: runtimeDir + "/docker.sock", InstanceRoot: dir + "/instances", ConfigRoot: dir + "/config", StateRoot: dir + "/state"}
	host := &domain.Host{AccessMode: domain.AccessModeLocal, RuntimeProfile: profile}
	runner, err := New(host)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating the caller's host cannot silently retarget an existing runner.
	profile.DockerSocket = "/var/run/docker.sock"
	result, err := runner.Docker(context.Background(), "inspect", "$(echo unexpected); literal ' argument")
	if err != nil {
		t.Fatal(err)
	}
	out := string(result.Stdout)
	if !strings.HasPrefix(out, "--host\nunix://"+runtimeDir+"/docker.sock\ninspect\n$(echo unexpected); literal ' argument\n") {
		t.Fatalf("incorrect argv: %s", out)
	}
	if !strings.Contains(out, "HOST=\nCONTEXT=\n") {
		t.Fatal("inherited ambient Docker routing")
	}
	result, err = runner.Shell(context.Background(), "docker inspect 'shell argument'", nil)
	if err != nil || !strings.Contains(string(result.Stdout), "--host\nunix://"+runtimeDir+"/docker.sock\ninspect\nshell argument") {
		t.Fatalf("shell adapter did not pin endpoint: %v", err)
	}
}

func TestRunnerCancellation(t *testing.T) {
	runner, err := New(&domain.Host{AccessMode: domain.AccessModeLocal})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = runner.Run(ctx, Command{Program: "/bin/sleep", Args: []string{"60"}, Timeout: time.Second})
	if err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
