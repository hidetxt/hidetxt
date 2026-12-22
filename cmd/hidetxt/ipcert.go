package main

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
	"hash/fnv"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

// ipCert keeps a Let's Encrypt certificate for the server's IP address. autocert orders names only and
// cannot ask for the short-lived profile that IP certificates require, so the order is placed here.
type ipCert struct {
	ip     netip.Addr
	dir    string // the certs folder next to the database
	caURL  string
	logger *log.Logger

	mu     sync.RWMutex
	cert   *tls.Certificate
	tokens sync.Map // http-01 token -> key authorization
}

// certFile is per CA as well: a certificate from a test CA must not be served once the real one is configured.
func (c *ipCert) certFile() string {
	name := "ip-" + c.ip.String()
	if c.caURL != "" && c.caURL != acme.LetsEncryptURL {
		h := fnv.New32a()
		h.Write([]byte(c.caURL))
		name += fmt.Sprintf("-%08x", h.Sum32())
	}
	return filepath.Join(c.dir, name+".pem")
}

// GetCertificate ignores the server name: browsers send none when the address is an IP.
func (c *ipCert) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.cert == nil {
		return nil, errors.New("certificate for " + c.ip.String() + " not issued yet")
	}
	return c.cert, nil
}

// HTTPHandler answers http-01 challenges and passes everything else on.
func (c *ipCert) HTTPHandler(next http.Handler) http.Handler {
	const prefix = "/.well-known/acme-challenge/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok, ok := strings.CutPrefix(r.URL.Path, prefix); ok {
			if ka, ok := c.tokens.Load(tok); ok {
				w.Header().Set("Content-Type", "text/plain")
				w.Write([]byte(ka.(string)))
				return
			}
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// renewAt is halfway through the lifetime, as Let's Encrypt advises for certificates under ten days: about three days
// of retries before a six-day certificate expires.
func renewAt(leaf *x509.Certificate) time.Time {
	return leaf.NotAfter.Add(-leaf.NotAfter.Sub(leaf.NotBefore) / 2)
}

// Run loads the saved certificate, then issues and renews it until ctx ends.
func (c *ipCert) Run(ctx context.Context) {
	// the "ready" line is what the installer waits for, on a restart as well as after an order
	if err := c.load(); err == nil {
		c.logger.Printf("certificate for %s ready, valid until %s", c.ip, c.leaf().NotAfter.UTC().Format(time.RFC3339))
	} else if !errors.Is(err, os.ErrNotExist) {
		c.logger.Printf("certificate for %s: saved copy unusable, ordering a new one: %v", c.ip, err)
	}
	wait := 2 * time.Minute
	for {
		next := time.Now()
		if leaf := c.leaf(); leaf != nil {
			next = renewAt(leaf)
		}
		// in steps of at most an hour: a paused VM's monotonic clock stops, the wall clock the dates use does not
		for d := time.Until(next); d > 0; d = time.Until(next) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(d, time.Hour)):
			}
		}
		octx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		err := c.issue(octx)
		cancel()
		if err == nil {
			c.logger.Printf("certificate for %s ready, valid until %s", c.ip, c.leaf().NotAfter.UTC().Format(time.RFC3339))
			wait = 2 * time.Minute
			// a clock far ahead puts the new certificate's renewal in the past; this keeps that from a tight loop
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Hour):
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		c.logger.Printf("certificate for %s: %v", c.ip, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, 30*time.Minute)
	}
}

func (c *ipCert) leaf() *x509.Certificate {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.cert == nil {
		return nil
	}
	return c.cert.Leaf
}

func (c *ipCert) load() error {
	b, err := os.ReadFile(c.certFile())
	if err != nil {
		return err
	}
	cert, err := tls.X509KeyPair(b, b)
	if err != nil {
		return err
	}
	if !cert.Leaf.NotAfter.After(time.Now()) {
		return errors.New("expired")
	}
	if !matchesIP(cert.Leaf, c.ip) {
		return errors.New("issued for another address")
	}
	c.set(&cert)
	return nil
}

func matchesIP(leaf *x509.Certificate, ip netip.Addr) bool {
	for _, a := range leaf.IPAddresses {
		if b, ok := netip.AddrFromSlice(a); ok && b.Unmap() == ip {
			return true
		}
	}
	return false
}

func (c *ipCert) set(cert *tls.Certificate) {
	c.mu.Lock()
	c.cert = cert
	c.mu.Unlock()
}

func (c *ipCert) issue(ctx context.Context) error {
	key, err := c.accountKey()
	if err != nil {
		return fmt.Errorf("account key: %w", err)
	}
	client := &acme.Client{Key: key, DirectoryURL: c.caURL, RetryBackoff: acmeBackoff}
	if _, err := client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return fmt.Errorf("register: %w", err)
	}
	dir, err := client.Discover(ctx)
	if err != nil {
		return fmt.Errorf("directory: %w", err)
	}
	var opts []acme.OrderOption
	// Let's Encrypt issues IP certificates only under this profile; a CA without profiles gets a plain order
	if _, ok := dir.Profiles["shortlived"]; ok {
		opts = append(opts, acme.WithOrderIssuanceProfile("shortlived"))
	}
	o, err := client.AuthorizeOrder(ctx, acme.IPIDs(c.ip.String()), opts...)
	if err != nil {
		return fmt.Errorf("order: %w", err)
	}
	for _, u := range o.AuthzURLs {
		if err := c.authorize(ctx, client, u); err != nil {
			return err
		}
	}
	if o, err = client.WaitOrder(ctx, o.URI); err != nil {
		return fmt.Errorf("order: %w", err)
	}
	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	// no common name: Let's Encrypt refuses an IP address there
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{IPAddresses: []net.IP{c.ip.AsSlice()}}, certKey)
	if err != nil {
		return err
	}
	// from the order, not its finalize URL: a CA need not name the order again in the finalize answer
	der, _, err := client.CreateCertFromOrder(ctx, o, csr, true)
	if err != nil {
		return fmt.Errorf("finalize: %w", err)
	}
	return c.save(der, certKey)
}

func (c *ipCert) authorize(ctx context.Context, client *acme.Client, url string) error {
	z, err := client.GetAuthorization(ctx, url)
	if err != nil {
		return fmt.Errorf("authorization: %w", err)
	}
	if z.Status == acme.StatusValid {
		return nil
	}
	var ch *acme.Challenge
	for _, x := range z.Challenges {
		if x.Type == "http-01" {
			ch = x
		}
	}
	if ch == nil {
		return errors.New("the CA offered no http-01 challenge")
	}
	ka, err := client.HTTP01ChallengeResponse(ch.Token)
	if err != nil {
		return err
	}
	c.tokens.Store(ch.Token, ka)
	defer c.tokens.Delete(ch.Token)
	if _, err := client.Accept(ctx, ch); err != nil {
		return fmt.Errorf("accept challenge: %w", err)
	}
	if _, err := client.WaitAuthorization(ctx, z.URI); err != nil {
		var ae *acme.AuthorizationError
		if errors.As(err, &ae) {
			// the usual cause is port 80 closed to the internet, so say so next to the CA's own words
			return fmt.Errorf("the CA could not check http://%s/ on port 80: %w", hostPort(c.ip), err)
		}
		return fmt.Errorf("authorization: %w", err)
	}
	return nil
}

func (c *ipCert) save(chain [][]byte, key *ecdsa.PrivateKey) error {
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	var b []byte
	b = append(b, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})...)
	for _, d := range chain {
		b = append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})...)
	}
	cert, err := tls.X509KeyPair(b, b)
	if err != nil {
		return err
	}
	// served even if the copy on disk fails: a retry would order, and count against the CA's limits, again
	c.set(&cert)
	if err := writeAtomic(c.certFile(), b); err != nil {
		c.logger.Printf("certificate for %s: issued, but not saved (it is ordered again after a restart): %v", c.ip, err)
	}
	return nil
}

// hostPort is the address as it goes in a URL: IPv6 in brackets.
func hostPort(ip netip.Addr) string {
	if ip.Is6() {
		return "[" + ip.String() + "]"
	}
	return ip.String()
}

func (c *ipCert) accountKey() (crypto.Signer, error) {
	path := filepath.Join(c.dir, "ip-acme-account.pem")
	if b, err := os.ReadFile(path); err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, errors.New(path + ": not a PEM key")
		}
		return x509.ParseECPrivateKey(blk.Bytes)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	kb, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	return k, writeAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}))
}

// acmeBackoff is the library's retry, except that a rate limit with a long wait fails at once: the error, with the
// CA's retry time, then reaches the log and the installer instead of a call that hangs for minutes.
func acmeBackoff(n int, _ *http.Request, res *http.Response) time.Duration {
	if res != nil {
		if d, ok := retryAfter(res.Header.Get("Retry-After")); ok {
			if d > 30*time.Second {
				return 0
			}
			return max(d, time.Second)
		}
		if res.StatusCode == http.StatusTooManyRequests {
			return 0
		}
	}
	return min(time.Duration(1<<min(n-1, 4))*time.Second, 10*time.Second)
}

// retryAfter reads a Retry-After header in seconds or as an HTTP date.
func retryAfter(v string) (time.Duration, bool) {
	if v == "" {
		return 0, false
	}
	if s, err := strconv.Atoi(v); err == nil {
		return time.Duration(s) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t), true
	}
	return 0, false
}

// writeAtomic leaves either the old file or the whole new one, readable only by this user.
func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
