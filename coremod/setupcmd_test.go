package coremod

import (
	"strings"
	"testing"
)

func TestReadPasswordStdin(t *testing.T) {
	password, err := readPasswordStdin(strings.NewReader("secret-pass\n"))
	if err != nil || password != "secret-pass" {
		t.Fatalf("unexpected password %q err=%v", password, err)
	}
	password, err = readPasswordStdin(strings.NewReader("no-newline"))
	if err != nil || password != "no-newline" {
		t.Fatalf("unexpected EOF password %q err=%v", password, err)
	}
}
