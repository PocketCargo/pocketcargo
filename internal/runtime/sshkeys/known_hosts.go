package sshkeys

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"

	"golang.org/x/crypto/ssh"
)

// TOFUCallback returns an ssh.HostKeyCallback that implements Trust On First Use.
//
//   - storedFingerprint: SHA256 fingerprint from a previous connection
//     ("SHA256:<base64>"). Empty string means this is the first connection.
//   - onFirstSeen: called with the observed fingerprint when storedFingerprint
//     is empty. Use this to persist the fingerprint. May be nil.
//
// Subsequent connections that present a different key are rejected, pointing to
// a possible MITM attack.
func TOFUCallback(storedFingerprint string, onFirstSeen func(string) error) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		current := Fingerprint(key)

		if storedFingerprint == "" {
			if onFirstSeen != nil {
				if err := onFirstSeen(current); err != nil {
					return fmt.Errorf("ssh: persist host key for %s: %w", hostname, err)
				}
			}
			return nil
		}

		if current != storedFingerprint {
			return fmt.Errorf(
				"ssh: host key mismatch for %s: stored %s got %s — "+
					"possible MITM; clear the stored fingerprint to re-trust this host",
				hostname, storedFingerprint, current,
			)
		}
		return nil
	}
}

// Fingerprint returns the SHA256 fingerprint of an SSH public key in the
// standard "SHA256:<base64>" format produced by ssh-keygen -lf.
func Fingerprint(key ssh.PublicKey) string {
	sum := sha256.Sum256(key.Marshal())
	return "SHA256:" + base64.StdEncoding.EncodeToString(sum[:])
}
