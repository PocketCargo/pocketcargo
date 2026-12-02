package sshexec

import (
	"errors"
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
)

func TestResolveInitialSSHAuthWithPassword(t *testing.T) {
	auth, privateKey, publicKey, mode, err := resolveInitialSSHAuth("", "TempPass-123")
	if err != nil {
		t.Fatalf("resolve auth with password: %v", err)
	}
	if auth == nil {
		t.Fatalf("expected auth method")
	}
	if mode != "password" {
		t.Fatalf("expected mode password, got %q", mode)
	}
	if strings.TrimSpace(privateKey) == "" || strings.TrimSpace(publicKey) == "" {
		t.Fatalf("expected generated keypair")
	}
}

func TestResolveInitialSSHAuthWithKey(t *testing.T) {
	privateKey, _, err := hostexec.GenerateSSHKeyPair()
	if err != nil {
		t.Fatalf("generate key pair: %v", err)
	}

	auth, persistedPrivate, publicKey, mode, err := resolveInitialSSHAuth(privateKey, "")
	if err != nil {
		t.Fatalf("resolve auth with key: %v", err)
	}
	if auth == nil {
		t.Fatalf("expected auth method")
	}
	if mode != "key" {
		t.Fatalf("expected mode key, got %q", mode)
	}
	if strings.TrimSpace(persistedPrivate) == "" || strings.TrimSpace(publicKey) == "" {
		t.Fatalf("expected resolved keys")
	}
}

func TestResolveInitialSSHAuthValidation(t *testing.T) {
	_, _, _, _, err := resolveInitialSSHAuth("", "")
	if !errors.Is(err, ErrMissingSSHAuth) {
		t.Fatalf("expected ErrMissingSSHAuth, got %v", err)
	}

	_, _, _, _, err = resolveInitialSSHAuth("private", "password")
	if !errors.Is(err, ErrAmbiguousSSHAuth) {
		t.Fatalf("expected ErrAmbiguousSSHAuth, got %v", err)
	}
}
