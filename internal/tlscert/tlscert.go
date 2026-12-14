// Package tlscert creates the self-signed certificate the app serves HTTPS with.
package tlscert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"niemandsland/internal/fsutil"
)

// Validity is how long a generated certificate is good for. Browsers reject
// certificates that are valid for longer than 398 days.
const Validity = 397 * 24 * time.Hour

// renewBefore is how much time a certificate must have left to be kept.
const renewBefore = 24 * time.Hour

// Ensure makes sure certPath and keyPath hold a usable certificate and key.
// A new self-signed pair is written when the files are missing, unreadable,
// mismatched or about to expire. created reports whether that happened.
func Ensure(certPath, keyPath string, now time.Time) (created bool, err error) {
	if usable(certPath, keyPath, now) {
		return false, nil
	}
	certPEM, keyPEM, err := generate(now)
	if err != nil {
		return false, err
	}
	for _, dir := range []string{filepath.Dir(certPath), filepath.Dir(keyPath)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false, fmt.Errorf("create %s: %w", dir, err)
		}
	}
	// The key goes first: a certificate without its key is never usable, and
	// the next start replaces both anyway.
	if err := fsutil.WriteAtomic(keyPath, keyPEM); err != nil {
		return false, err
	}
	if err := fsutil.WriteAtomic(certPath, certPEM); err != nil {
		return false, err
	}
	return true, nil
}

// Fingerprint returns the SHA-256 fingerprint of the certificate at certPath,
// in the colon-separated form browsers show.
func Fingerprint(certPath string) (string, error) {
	pemBytes, err := os.ReadFile(certPath) //nolint:gosec // The certificate path is an operator setting.
	if err != nil {
		return "", fmt.Errorf("read certificate: %w", err)
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", fmt.Errorf("%s is not a PEM certificate", certPath)
	}
	sum := sha256.Sum256(block.Bytes)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":"), nil
}

// usable reports whether the pair loads, matches and is still valid for a
// while at now.
func usable(certPath, keyPath string, now time.Time) bool {
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil || len(pair.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return false
	}
	return now.After(leaf.NotBefore) && now.Add(renewBefore).Before(leaf.NotAfter)
}

// generate builds a self-signed certificate for this machine.
func generate(now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("generate serial number: %w", err)
	}
	// The certificate signs itself, so it is its own trust anchor. Marking it
	// as a CA lets tools such as curl use it with --cacert.
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Niemandsland"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(Validity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames(),
		IPAddresses:           ipAddresses(),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("create certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("encode key: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

// dnsNames returns the host names the certificate is valid for.
func dnsNames() []string {
	names := []string{"localhost"}
	if host, err := os.Hostname(); err == nil && host != "" && host != "localhost" && net.ParseIP(host) == nil {
		names = append(names, host)
	}
	return names
}

// ipAddresses returns the IP addresses the certificate is valid for: the
// loopback addresses, and every other address of this machine, so the app
// can also be reached from a phone on the same network.
func ipAddresses() []net.IP {
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	seen := map[string]bool{"127.0.0.1": true, "::1": true}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() || ipnet.IP.IsUnspecified() || seen[ipnet.IP.String()] {
			continue
		}
		seen[ipnet.IP.String()] = true
		ips = append(ips, ipnet.IP)
	}
	return ips
}
