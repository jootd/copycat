package share

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

// certs supplies the certificate for one IP address. Let's Encrypt issues only
// 5 a week for the same address, so they are kept and used again.
type certs struct {
	ip, dir   string
	directory string // ACME server
	accept    func(terms string) bool

	mu        sync.Mutex
	current   *tls.Certificate
	challenge *tls.Certificate
}

func newCerts(ip, dir string, accept func(string) bool) (*certs, error) {
	c := &certs{ip: ip, directory: acme.LetsEncryptURL, accept: accept}
	if v := os.Getenv("COPYCAT_ACME_DIRECTORY"); v != "" { // another ACME server, for testing
		c.directory = v
	}
	u, err := url.Parse(c.directory)
	if err != nil {
		return nil, err
	}
	c.dir = filepath.Join(dir, "certificates", u.Hostname())
	return c, os.MkdirAll(c.dir, 0o700)
}

func (c *certs) get(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Equal(hello.SupportedProtos, []string{acme.ALPNProto}) {
		if c.challenge == nil {
			return nil, errors.New("no challenge is running")
		}
		return c.challenge, nil
	}
	return c.current, nil
}

func (c *certs) set(current, challenge *tls.Certificate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if current != nil {
		c.current = current
	}
	c.challenge = challenge
}

func (c *certs) file() string { return filepath.Join(c.dir, c.ip+".pem") }

// load uses a saved certificate if it stays valid until the given time.
func (c *certs) load(until time.Time) bool {
	cert, err := tls.LoadX509KeyPair(c.file(), c.file())
	if err != nil || cert.Leaf.VerifyHostname(c.ip) != nil || cert.Leaf.NotAfter.Before(until) || time.Now().Before(cert.Leaf.NotBefore) {
		return false
	}
	c.set(&cert, nil)
	return true
}

// placeholder is enough to test that the port can be reached.
func (c *certs) placeholder() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return err
	}
	c.set(&tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil)
	return nil
}

// issue gets a new certificate. The ACME server checks the address by
// connecting to it, and get answers that.
func (c *certs) issue(ctx context.Context) error {
	account, fresh, err := c.account()
	if err != nil {
		return err
	}
	client := &acme.Client{Key: account, DirectoryURL: c.directory, UserAgent: "copycat"}
	declined := false
	_, err = client.Register(ctx, &acme.Account{}, func(terms string) bool {
		// An account that exists has accepted them before.
		declined = fresh && !c.accept(terms)
		return !declined
	})
	if declined {
		_ = os.Remove(filepath.Join(c.dir, "account.pem"))
		return errors.New("a certificate needs those terms to be accepted")
	}
	if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		if fresh {
			_ = os.Remove(filepath.Join(c.dir, "account.pem"))
		}
		return err
	}

	order, err := client.AuthorizeOrder(ctx, acme.IPIDs(c.ip), acme.WithOrderIssuanceProfile("shortlived"))
	if err != nil {
		return err
	}
	defer c.set(nil, nil)
	for _, u := range order.AuthzURLs {
		a, err := client.GetAuthorization(ctx, u)
		if err != nil {
			return err
		}
		if a.Status == acme.StatusValid {
			continue
		}
		i := slices.IndexFunc(a.Challenges, func(ch *acme.Challenge) bool { return ch.Type == "tls-alpn-01" })
		if i < 0 {
			return errors.New("the certificate service offered no check that copycat can answer")
		}
		proof, err := client.TLSALPN01ChallengeCert(a.Challenges[i].Token, c.ip)
		if err != nil {
			return err
		}
		c.set(nil, &proof)
		if _, err := client.Accept(ctx, a.Challenges[i]); err != nil {
			return err
		}
		if _, err := client.WaitAuthorization(ctx, a.URI); err != nil {
			return err
		}
	}
	uri := order.URI // later answers leave it out
	if order, err = client.WaitOrder(ctx, uri); err != nil {
		return err
	}
	order.URI = uri

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{IPAddresses: []net.IP{net.ParseIP(c.ip)}}, key)
	if err != nil {
		return err
	}
	chain, _, err := client.CreateCertFromOrder(ctx, order, csr, true)
	if err != nil {
		return err
	}
	b, err := keyPEM(key)
	if err != nil {
		return err
	}
	for _, der := range chain {
		b = append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	cert, err := tls.X509KeyPair(b, b)
	if err != nil {
		return err
	}
	c.set(&cert, nil)
	if err := save(c.file(), b); err != nil {
		return fmt.Errorf("the certificate could not be saved: %w", err)
	}
	return nil
}

// account loads the ACME account key, or makes one.
func (c *certs) account() (key crypto.Signer, fresh bool, err error) {
	path := filepath.Join(c.dir, "account.pem")
	if b, err := os.ReadFile(path); err == nil {
		if block, _ := pem.Decode(b); block != nil {
			if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
				return k, false, nil
			}
		}
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, false, err
	}
	b, err := keyPEM(k)
	if err != nil {
		return nil, false, err
	}
	return k, true, save(path, b)
}

func keyPEM(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalECPrivateKey(k)
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), err
}

// save writes beside the old file and swaps, readable only by the user.
func save(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
