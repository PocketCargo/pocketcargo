package sshexec

import (
	"context"
	"errors"
	"testing"
)

func TestRunValidatesInput(t *testing.T) {
	_, err := Run(context.Background(), RunInput{Command: "true"})
	if !errors.Is(err, ErrMissingSSHHost) {
		t.Fatalf("expected missing host error, got %v", err)
	}
	_, err = Run(context.Background(), RunInput{IP: "127.0.0.1", Command: "true"})
	if !errors.Is(err, ErrMissingSSHAuth) {
		t.Fatalf("expected missing auth error, got %v", err)
	}
	_, err = Run(context.Background(), RunInput{IP: "127.0.0.1", Password: "fixture"})
	if err == nil || err.Error() != "ssh command is required" {
		t.Fatalf("expected command error, got %v", err)
	}
}
