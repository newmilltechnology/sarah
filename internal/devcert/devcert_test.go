package devcert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestGenerateWritesParseableFiles(t *testing.T) {
	dir := t.TempDir()
	if err := Generate(dir); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	certPEM, err := os.ReadFile(filepath.Join(dir, certFile))
	if err != nil {
		t.Fatalf("reading cert.pem: %v", err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatal("cert.pem is not a CERTIFICATE PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parsing certificate: %v", err)
	}

	if len(cert.DNSNames) != 1 || cert.DNSNames[0] != "localhost" {
		t.Errorf("DNSNames = %v, want [localhost]", cert.DNSNames)
	}
	if len(cert.IPAddresses) != 1 || !cert.IPAddresses[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Errorf("IPAddresses = %v, want [127.0.0.1]", cert.IPAddresses)
	}

	span := cert.NotAfter.Sub(cert.NotBefore)
	if span < validity-2*time.Second || span > validity+2*time.Second {
		t.Errorf("validity span is %v, want about %v", span, validity)
	}
	if time.Until(cert.NotAfter) < 89*24*time.Hour {
		t.Errorf("certificate expires too soon: %v", cert.NotAfter)
	}

	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("certificate key is %T, want *ecdsa.PublicKey", cert.PublicKey)
	}
	if key.Curve != elliptic.P256() {
		t.Errorf("certificate curve is %v, want P-256", key.Curve)
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		t.Errorf("certificate is not self-signed: %v", err)
	}

	keyPEM, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatalf("reading key.pem: %v", err)
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil || keyBlock.Type != "EC PRIVATE KEY" {
		t.Fatal("key.pem is not an EC PRIVATE KEY PEM block")
	}
	priv, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		t.Fatalf("parsing private key: %v", err)
	}
	if !priv.PublicKey.Equal(key) {
		t.Error("key.pem does not match the certificate's public key")
	}
	if priv.Curve != elliptic.P256() {
		t.Errorf("key curve is %v, want P-256", priv.Curve)
	}
}

func TestGenerateRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := Generate(dir); err != nil {
		t.Fatalf("first Generate: %v", err)
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading dir: %v", err)
	}
	if err := Generate(dir); err == nil {
		t.Fatal("second Generate succeeded, want refusal")
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading dir: %v", err)
	}
	if len(before) != len(after) {
		t.Errorf("second Generate changed the directory contents")
	}
}

func TestGenerateRefusesExistingCertOrKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, certFile), []byte("existing"), 0o600); err != nil {
		t.Fatalf("writing existing cert.pem: %v", err)
	}
	if err := Generate(dir); err == nil {
		t.Error("Generate with existing cert.pem succeeded, want refusal")
	}

	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, keyFile), []byte("existing"), 0o600); err != nil {
		t.Fatalf("writing existing key.pem: %v", err)
	}
	if err := Generate(dir); err == nil {
		t.Error("Generate with existing key.pem succeeded, want refusal")
	}
}

// TestGenerateCertificateIsNotCA checks that the development certificate is a
// plain end-entity certificate: it is not a certificate authority, it cannot
// sign other certificates, and it still verifies for localhost and 127.0.0.1
// against a pool holding only itself.
func TestGenerateCertificateIsNotCA(t *testing.T) {
	dir := t.TempDir()
	if err := Generate(dir); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	certPEM, err := os.ReadFile(filepath.Join(dir, certFile))
	if err != nil {
		t.Fatalf("reading cert.pem: %v", err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatal("cert.pem is not a CERTIFICATE PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parsing certificate: %v", err)
	}

	if cert.IsCA {
		t.Error("IsCA is true, want false")
	}
	if !cert.BasicConstraintsValid {
		t.Error("BasicConstraintsValid is false, want true")
	}
	if cert.KeyUsage&x509.KeyUsageCertSign != 0 {
		t.Errorf("KeyUsage %d has the CertSign bit, want none", cert.KeyUsage)
	}
	if cert.KeyUsage != x509.KeyUsageDigitalSignature {
		t.Errorf("KeyUsage = %d, want DigitalSignature only (%d)", cert.KeyUsage, x509.KeyUsageDigitalSignature)
	}
	hasServerAuth := false
	for _, usage := range cert.ExtKeyUsage {
		if usage == x509.ExtKeyUsageServerAuth {
			hasServerAuth = true
		}
	}
	if !hasServerAuth {
		t.Errorf("ExtKeyUsage = %v, want it to include ServerAuth", cert.ExtKeyUsage)
	}

	pool := x509.NewCertPool()
	pool.AddCert(cert)
	for _, name := range []string{"localhost", "127.0.0.1"} {
		if _, err := cert.Verify(x509.VerifyOptions{
			DNSName:     name,
			Roots:       pool,
			CurrentTime: time.Now(),
		}); err != nil {
			t.Errorf("Verify for %q: %v", name, err)
		}
		if err := cert.VerifyHostname(name); err != nil {
			t.Errorf("VerifyHostname for %q: %v", name, err)
		}
	}
}

func TestGenerateFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not honour POSIX file modes")
	}
	dir := t.TempDir()
	if err := Generate(dir); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	keyInfo, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatalf("stat key.pem: %v", err)
	}
	if keyInfo.Mode().Perm() != 0o600 {
		t.Errorf("key.pem mode is %v, want 0600", keyInfo.Mode().Perm())
	}
	certInfo, err := os.Stat(filepath.Join(dir, certFile))
	if err != nil {
		t.Fatalf("stat cert.pem: %v", err)
	}
	if certInfo.Mode().Perm() != 0o644 {
		t.Errorf("cert.pem mode is %v, want 0644", certInfo.Mode().Perm())
	}
}
