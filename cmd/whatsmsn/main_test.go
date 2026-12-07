package main

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLoopbackLeafAndIdempotentProvision(t *testing.T) {
	d := t.TempDir()
	cert, key := filepath.Join(d, "leaf.pem"), filepath.Join(d, "key.pem")
	if err := initTLS(cert, key); err != nil {
		t.Fatal(err)
	}
	a, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	x, err := x509.ParseCertificate(a.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if x.IsCA || x.KeyUsage&x509.KeyUsageCertSign != 0 || x.VerifyHostname("localhost") != nil || x.VerifyHostname("127.0.0.1") != nil || x.VerifyHostname("login.live.com") == nil {
		t.Fatal("certificate scope exceeds loopback")
	}
	if err := initTLS(cert, key); err != nil {
		t.Fatal(err)
	}
	b, _ := tls.LoadX509KeyPair(cert, key)
	if !x.Equal(b.Leaf) {
		t.Fatal("provision replaced a trusted certificate")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if initTLS(cert, key) == nil {
		t.Fatal("accepted partial keypair")
	}
}
func TestRefuseExternalListeners(t *testing.T) {
	for _, s := range []string{"0.0.0.0:0", ":0", "example.com:0", "192.0.2.2:0"} {
		if l, err := listen(s); err == nil {
			l.Close()
			t.Fatal("bound disallowed listener", s)
		}
	}
	l, err := listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
func TestLocalCredentialSurvivesRestart(t *testing.T) {
	d := t.TempDir()
	a, err := storedSecret(d, "messenger-password", 8)
	if err != nil {
		t.Fatal(err)
	}
	b, err := storedSecret(d, "messenger-password", 8)
	if err != nil || a != b || len(a) != 16 {
		t.Fatal("credential changed or exceeds legacy limit")
	}
	root, err := storedSecret(d, "messenger-ticket-key", 32)
	if err != nil || len(root) != 64 || root == a {
		t.Fatal("invalid signing key")
	}
	reopened, err := storedSecret(d, "messenger-ticket-key", 32)
	if err != nil || reopened != root {
		t.Fatal("restart invalidated cached tickets")
	}
	f, err := os.Create(filepath.Join(d, "messenger-password"))
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(f, "broken")
	f.Close()
	if _, err = storedSecret(d, "messenger-password", 8); err == nil {
		t.Fatal("silently replaced broken credential")
	}
}
