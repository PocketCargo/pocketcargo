package pbapp

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
)

func writeSelfSignedCert(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "pc.example.com"},
		DNSNames:     []string{"pc.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func TestConfigureCustomTLS(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeSelfSignedCert(t, dir)
	event := &core.ServeEvent{Server: &http.Server{TLSConfig: nil}}
	if err := configureCustomTLS(event, appkit.Config{TLSCertFile: certPath, TLSKeyFile: keyPath}); err != nil {
		t.Fatal(err)
	}
	if event.Server.TLSConfig == nil || len(event.Server.TLSConfig.Certificates) != 1 || event.Server.TLSConfig.GetCertificate != nil {
		t.Fatalf("custom TLS was not installed: %+v", event.Server.TLSConfig)
	}
	if len(event.Server.TLSConfig.NextProtos) != 2 || event.Server.TLSConfig.NextProtos[0] != "h2" {
		t.Fatalf("unexpected NextProtos: %+v", event.Server.TLSConfig.NextProtos)
	}
	if err := configureCustomTLS(&core.ServeEvent{Server: &http.Server{}}, appkit.Config{TLSCertFile: certPath}); err == nil {
		t.Fatal("expected missing key error")
	}
	bad := filepath.Join(dir, "bad.pem")
	if err := os.WriteFile(bad, []byte("not a cert"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := configureCustomTLS(&core.ServeEvent{Server: &http.Server{}}, appkit.Config{TLSCertFile: bad, TLSKeyFile: keyPath}); err == nil {
		t.Fatal("expected invalid certificate error")
	}
}
