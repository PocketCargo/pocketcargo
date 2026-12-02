package vpsapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestAttachHostRejectsUnsafeInputs(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	valid := attachRequest{Name: "fixture", AccessMode: "ssh", IP: "example.test", SSHUser: "pcops", SSHKey: string(pem.EncodeToMemory(block)), Fingerprint: "SHA256:fixture", ToolsImage: "sha256:" + strings.Repeat("a", 64)}
	t.Setenv("POCKETCARGO_RUNTIME_TOOLS_IMAGE", "")
	host, _, err := attachHost(valid, "owner", false, true)
	if err != nil || host.ConfigureSSH || host.SSHPassword != "" || host.SetupMode != "attach_rootless" {
		t.Fatalf("unexpected attachment %v %v", host, err)
	}
	for _, tc := range []struct {
		name string
		edit func(*attachRequest)
	}{
		{"root", func(r *attachRequest) { r.SSHUser = "root" }},
		{"missing fingerprint", func(r *attachRequest) { r.Fingerprint = "" }},
		{"invalid key", func(r *attachRequest) { r.SSHKey = "invalid" }},
		{"mutable image", func(r *attachRequest) { r.ToolsImage = "example:latest" }},
		{"invalid port", func(r *attachRequest) { r.SSHPort = 65536 }},
		{"invalid address", func(r *attachRequest) { r.IP = "host\nother" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := valid
			tc.edit(&r)
			if _, _, err := attachHost(r, "owner", false, true); err == nil {
				t.Fatal("accepted invalid attachment")
			}
		})
	}
	local := attachRequest{Name: "local", AccessMode: "local"}
	if _, _, err = attachHost(local, "owner", false, true); err == nil {
		t.Fatal("accepted disabled local mode")
	}
	if _, _, err = attachHost(local, "owner", true, true); err != nil {
		t.Fatal(err)
	}
	local.SSHKey = valid.SSHKey
	if _, _, err = attachHost(local, "owner", true, true); err == nil {
		t.Fatal("accepted local SSH credentials")
	}
}
