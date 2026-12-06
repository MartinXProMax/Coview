package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Identity is this machine's one certificate. It is both the viewer's Moonlight client cert
// and the host's Sunshine server cert, so room members only need to swap this cert to trust each other.
type Identity struct {
	CertPath, KeyPath, CertPEM string
}

// UUID is a stable Sunshine uniqueid derived from the cert, so Moonlight keeps recognizing this host.
func (id Identity) UUID() string {
	h := sha256.Sum256([]byte(id.CertPEM))
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// loadIdentity reads identity.pem/identity.key from dir, creating a self-signed RSA-2048 pair the first time.
func loadIdentity(dir string) (Identity, error) {
	id := Identity{CertPath: filepath.Join(dir, "identity.pem"), KeyPath: filepath.Join(dir, "identity.key")}
	if b, err := os.ReadFile(id.CertPath); err == nil {
		if _, err := os.Stat(id.KeyPath); err == nil {
			id.CertPEM = string(b)
			return id, nil
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return id, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "CoView"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(20, 0, 0),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return id, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return id, err
	}
	id.CertPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return id, err
	}
	if err := os.WriteFile(id.KeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return id, err
	}
	return id, os.WriteFile(id.CertPath, []byte(id.CertPEM), 0o644)
}
