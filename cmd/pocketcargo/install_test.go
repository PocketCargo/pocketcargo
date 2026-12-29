package main

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

func TestPromptRequiredStringStopsAtEOF(t *testing.T) {
	_, err := promptRequiredString(bufio.NewReader(strings.NewReader("")), io.Discard, "Public domain", "")
	if err == nil {
		t.Fatal("expected EOF to return an error instead of looping")
	}
}

func TestPromptAdminEmailRejectsMalformedInput(t *testing.T) {
	var out strings.Builder
	email, err := promptAdminEmail(bufio.NewReader(strings.NewReader("not-an-email\nuser@example.com\n")), &out)
	if err != nil {
		t.Fatal(err)
	}
	if email != "user@example.com" {
		t.Fatalf("unexpected email: %q", email)
	}
	if !strings.Contains(out.String(), "valid email") {
		t.Fatalf("expected validation feedback, got %q", out.String())
	}
}

func TestPromptBoolRejectsEOF(t *testing.T) {
	_, err := promptBool(bufio.NewReader(strings.NewReader("")), io.Discard, "Proceed", true)
	if err == nil {
		t.Fatal("expected EOF to return an error instead of accepting the default")
	}
}

func TestPromptNewPasswordTrimsInput(t *testing.T) {
	input := "  secretpass  \nsecretpass\n"
	password, err := promptNewPassword(bufio.NewReader(strings.NewReader(input)), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if password != "secretpass" {
		t.Fatalf("unexpected password: %q", password)
	}
}

func TestPromptAdminEmailRequiresRegisteredDomain(t *testing.T) {
	var out strings.Builder
	input := "admin@host\nuser@-bad.com\nadmin@example.com\n"
	email, err := promptAdminEmail(bufio.NewReader(strings.NewReader(input)), &out)
	if err != nil {
		t.Fatal(err)
	}
	if email != "admin@example.com" {
		t.Fatalf("unexpected email: %q", email)
	}
}

func TestPromptNewPasswordRejectsOverBcryptByteLimit(t *testing.T) {
	tooLong := strings.Repeat("é", 40) // 80 bytes, 40 runes
	input := tooLong + "\npassword123\npassword123\n"
	password, err := promptNewPassword(bufio.NewReader(strings.NewReader(input)), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if password != "password123" {
		t.Fatalf("unexpected password: %q", password)
	}
}

func TestPromptChoiceRejectsEOF(t *testing.T) {
	if _, err := promptChoice(bufio.NewReader(strings.NewReader("")), io.Discard, "Mode", []string{"a", "b"}, "a"); err == nil {
		t.Fatal("expected EOF to return an error")
	}
	if _, err := promptChoice(bufio.NewReader(strings.NewReader("")), io.Discard, "Mode", []string{"a", "b"}, "invalid"); err == nil {
		t.Fatal("expected EOF with invalid default to return an error")
	}
}
