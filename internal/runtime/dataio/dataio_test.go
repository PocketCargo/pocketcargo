package dataio

import (
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestHelperHasScopedMountAndNoHostPrivileges(t *testing.T) {
	e := &Executor{profile: domain.HostRuntimeProfile{InstanceRoot: "/home/ops/instances", DockerSocket: "/run/user/1001/docker.sock", DockerBinary: "/home/ops/bin/docker", ToolsImage: "sha256:" + strings.Repeat("a", 64)}}
	command := e.command("pc-data-test", `cat > "$1"`, strings.NewReader("private-value"), "/home/ops/instances/a/.env")
	args := strings.Join(command.Args, "\n")
	for _, required := range []string{"unix:///run/user/1001/docker.sock", "--network\nnone", "--cap-drop\nALL", "--read-only", "--security-opt\nno-new-privileges", "--interactive", "type=bind,src=/home/ops/instances,dst=/home/ops/instances"} {
		if !strings.Contains(args, required) {
			t.Fatalf("missing helper boundary %q", required)
		}
	}
	for _, forbidden := range []string{"--privileged", "/var/run/docker.sock", "/home/ops/.ssh", "private-value"} {
		if strings.Contains(args, forbidden) {
			t.Fatalf("unsafe helper argv %q", forbidden)
		}
	}
	if command.Stdin == nil {
		t.Fatal("content must stream through stdin")
	}
}
func TestDataPathMustRemainUnderInstanceRoot(t *testing.T) {
	e := &Executor{profile: domain.HostRuntimeProfile{InstanceRoot: "/home/ops/instances"}}
	for _, target := range []string{"/home/ops/instances", "/home/ops/instances/../.ssh/id", "/home/ops/instances-else/file", "relative", "/etc/passwd"} {
		if e.CheckPath(target) == nil {
			t.Fatalf("accepted %s", target)
		}
	}
	if err := e.CheckPath("/home/ops/instances/a/versions/v1/.env"); err != nil {
		t.Fatal(err)
	}
}
func TestToolsMustBeImmutable(t *testing.T) {
	for _, image := range []string{"", "runtime:latest", "--privileged", "repo@sha256:abcd"} {
		if imageDigest.MatchString(image) {
			t.Fatalf("accepted %q", image)
		}
	}
	for _, image := range []string{"sha256:" + strings.Repeat("a", 64), "ghcr.io/pocketcargo/runtime@sha256:" + strings.Repeat("a", 64)} {
		if !imageDigest.MatchString(image) {
			t.Fatalf("rejected %q", image)
		}
	}
}
