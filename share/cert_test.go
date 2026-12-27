package share

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"testing"
	"time"
)

func TestCertificateReuse(t *testing.T) {
	c, err := newCerts("203.0.113.5", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.load(time.Now()) {
		t.Error("loaded nothing")
	}
	write := func(ip string) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour),
			NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP(ip)}}, &x509.Certificate{}, key.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := keyPEM(key)
		if err := save(c.file(), append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)); err != nil {
			t.Fatal(err)
		}
	}
	write("203.0.113.5")
	if fi, _ := os.Stat(c.file()); fi.Mode().Perm() != 0o600 {
		t.Errorf("others can read the key: %v", fi.Mode())
	}
	if !c.load(time.Now().Add(30 * time.Minute)) {
		t.Error("a valid certificate was not used")
	}
	if c.load(time.Now().Add(2 * time.Hour)) {
		t.Error("used a certificate that ends too early")
	}
	if _, err := c.get(&tls.ClientHelloInfo{SupportedProtos: []string{"acme-tls/1"}}); err == nil {
		t.Error("answered a challenge that is not running")
	}
	write("203.0.113.6")
	if c.load(time.Now()) {
		t.Error("used a certificate for another address")
	}
}
