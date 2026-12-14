package tlscert

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func paths(t *testing.T) (string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tls")
	return filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
}

func load(t *testing.T, certPath, keyPath string) *x509.Certificate {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatalf("load pair: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return leaf
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func containsIP(list []net.IP, want string) bool {
	for _, ip := range list {
		if ip.String() == want {
			return true
		}
	}
	return false
}

func TestEnsureCreatesUsablePair(t *testing.T) {
	certPath, keyPath := paths(t)
	now := time.Now()

	created, err := Ensure(certPath, keyPath, now)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !created {
		t.Fatal("created = false, want true")
	}

	leaf := load(t, certPath, keyPath)
	if !leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		t.Errorf("key usage = %v, IsCA = %v", leaf.KeyUsage, leaf.IsCA)
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Errorf("extended key usage = %v, want server auth", leaf.ExtKeyUsage)
	}
	if !contains(leaf.DNSNames, "localhost") {
		t.Errorf("DNS names = %v, want localhost", leaf.DNSNames)
	}
	for _, want := range []string{"127.0.0.1", "::1"} {
		if !containsIP(leaf.IPAddresses, want) {
			t.Errorf("IP addresses = %v, want %s", leaf.IPAddresses, want)
		}
	}
	if !leaf.NotAfter.After(now.Add(Validity-time.Minute)) || leaf.NotAfter.After(now.Add(Validity+time.Minute)) {
		t.Errorf("NotAfter = %v, want about %v", leaf.NotAfter, now.Add(Validity))
	}
	if leaf.NotBefore.After(now) {
		t.Errorf("NotBefore = %v, want before now", leaf.NotBefore)
	}

	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("key permissions = %o, want 600", perm)
	}
}

func TestEnsureKeepsExistingPair(t *testing.T) {
	certPath, keyPath := paths(t)
	now := time.Now()
	if _, err := Ensure(certPath, keyPath, now); err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	certBefore, err := os.ReadFile(certPath) //nolint:gosec // Path is under the test's temporary directory.
	if err != nil {
		t.Fatalf("read certificate: %v", err)
	}

	created, err := Ensure(certPath, keyPath, now.Add(30*24*time.Hour))
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if created {
		t.Fatal("created = true for a valid pair, want false")
	}
	certAfter, err := os.ReadFile(certPath) //nolint:gosec // Path is under the test's temporary directory.
	if err != nil {
		t.Fatalf("read certificate: %v", err)
	}
	if string(certBefore) != string(certAfter) {
		t.Error("the certificate was replaced")
	}
}

func TestEnsureReplacesExpiredPair(t *testing.T) {
	certPath, keyPath := paths(t)
	now := time.Now()
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	certPEM, keyPEM, err := generate(now.Add(-Validity - 48*time.Hour))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	created, err := Ensure(certPath, keyPath, now)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !created {
		t.Fatal("created = false for an expired pair, want true")
	}
	if leaf := load(t, certPath, keyPath); !leaf.NotAfter.After(now.Add(Validity - time.Minute)) {
		t.Errorf("NotAfter = %v, want after now", leaf.NotAfter)
	}
}

func TestEnsureReplacesUnreadablePair(t *testing.T) {
	certPath, keyPath := paths(t)
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	if err := os.WriteFile(certPath, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if err := os.WriteFile(keyPath, []byte("not a key"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	created, err := Ensure(certPath, keyPath, time.Now())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !created {
		t.Fatal("created = false for an unreadable pair, want true")
	}
	load(t, certPath, keyPath)
}

func TestFingerprint(t *testing.T) {
	certPath, keyPath := paths(t)
	if _, err := Ensure(certPath, keyPath, time.Now()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	got, err := Fingerprint(certPath)
	if err != nil {
		t.Fatalf("Fingerprint: %v", err)
	}
	parts := strings.Split(got, ":")
	if len(parts) != sha256.Size {
		t.Fatalf("fingerprint has %d parts, want %d: %s", len(parts), sha256.Size, got)
	}

	pemBytes, err := os.ReadFile(certPath) //nolint:gosec // Path is under the test's temporary directory.
	if err != nil {
		t.Fatalf("read certificate: %v", err)
	}
	block, _ := pem.Decode(pemBytes)
	sum := sha256.Sum256(block.Bytes)
	want := make([]string, len(sum))
	for i, b := range sum {
		want[i] = strings.ToUpper(hex2(b))
	}
	if got != strings.Join(want, ":") {
		t.Errorf("fingerprint = %s, want %s", got, strings.Join(want, ":"))
	}
}

func hex2(b byte) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[b>>4], digits[b&0x0f]})
}

func TestFingerprintRejectsMissingFile(t *testing.T) {
	certPath, _ := paths(t)
	if _, err := Fingerprint(certPath); err == nil {
		t.Fatal("Fingerprint of a missing file returned no error")
	}
}
