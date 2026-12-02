package sshkeys_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"golang.org/x/crypto/ssh"
)

func generateTestKey(t *testing.T) (ssh.PublicKey, ssh.PublicKey) {
	t.Helper()
	_, privA, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key A: %v", err)
	}
	signerA, err := ssh.NewSignerFromKey(privA)
	if err != nil {
		t.Fatalf("signer A: %v", err)
	}
	_, privB, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key B: %v", err)
	}
	signerB, err := ssh.NewSignerFromKey(privB)
	if err != nil {
		t.Fatalf("signer B: %v", err)
	}
	return signerA.PublicKey(), signerB.PublicKey()
}

func stubAddr() net.Addr {
	addr, _ := net.ResolveTCPAddr("tcp", "127.0.0.1:22")
	return addr
}

func TestFingerprint(t *testing.T) {
	pubA, pubB := generateTestKey(t)

	fpA := sshkeys.Fingerprint(pubA)
	fpB := sshkeys.Fingerprint(pubB)

	if !strings.HasPrefix(fpA, "SHA256:") {
		t.Errorf("fingerprint A missing SHA256: prefix: %s", fpA)
	}
	if fpA == fpB {
		t.Errorf("different keys should produce different fingerprints")
	}
	// Fingerprint is deterministic
	if sshkeys.Fingerprint(pubA) != fpA {
		t.Errorf("fingerprint not deterministic")
	}
}

func TestTOFUCallback_FirstSeen_Accepted(t *testing.T) {
	pubA, _ := generateTestKey(t)

	var persisted string
	cb := sshkeys.TOFUCallback("", func(fp string) error {
		persisted = fp
		return nil
	})

	if err := cb("host:22", stubAddr(), pubA); err != nil {
		t.Fatalf("first connection should be accepted, got: %v", err)
	}
	if persisted == "" {
		t.Fatalf("onFirstSeen should have been called with fingerprint")
	}
	if persisted != sshkeys.Fingerprint(pubA) {
		t.Errorf("persisted fingerprint mismatch: got %s want %s", persisted, sshkeys.Fingerprint(pubA))
	}
}

func TestTOFUCallback_FirstSeen_NilPersist(t *testing.T) {
	pubA, _ := generateTestKey(t)

	// nil onFirstSeen must not panic and must accept
	cb := sshkeys.TOFUCallback("", nil)
	if err := cb("host:22", stubAddr(), pubA); err != nil {
		t.Fatalf("first connection with nil persist should be accepted: %v", err)
	}
}

func TestTOFUCallback_SubsequentSeen_SameKey(t *testing.T) {
	pubA, _ := generateTestKey(t)
	storedFP := sshkeys.Fingerprint(pubA)

	cb := sshkeys.TOFUCallback(storedFP, nil)
	if err := cb("host:22", stubAddr(), pubA); err != nil {
		t.Fatalf("same key should be accepted: %v", err)
	}
}

func TestTOFUCallback_SubsequentSeen_DifferentKey_Rejected(t *testing.T) {
	pubA, pubB := generateTestKey(t)
	storedFP := sshkeys.Fingerprint(pubA)

	cb := sshkeys.TOFUCallback(storedFP, nil)
	err := cb("host:22", stubAddr(), pubB)
	if err == nil {
		t.Fatalf("different key should be rejected")
	}
	if !strings.Contains(err.Error(), "host key mismatch") {
		t.Errorf("error should mention mismatch, got: %v", err)
	}
	if !strings.Contains(err.Error(), "MITM") {
		t.Errorf("error should mention MITM, got: %v", err)
	}
}

func TestTOFUCallback_PersistError_PropagatedToCallback(t *testing.T) {
	pubA, _ := generateTestKey(t)

	cb := sshkeys.TOFUCallback("", func(fp string) error {
		return fmt.Errorf("storage unavailable")
	})
	err := cb("host:22", stubAddr(), pubA)
	if err == nil {
		t.Fatalf("persist error should be propagated")
	}
	if !strings.Contains(err.Error(), "storage unavailable") {
		t.Errorf("expected storage error in message, got: %v", err)
	}
}
