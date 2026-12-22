package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
)

func TestPublicAddr(t *testing.T) {
	for a, want := range map[string]bool{"91.232.105.107": true, "2a01:4f8::1": true, "198.18.0.1": false, "203.0.113.5": false, "2001:db8::1": false, "10.10.10.146": false,
		"192.168.1.2": false, "127.0.0.1": false, "100.64.1.1": false, "169.254.1.1": false, "fe80::1": false, "::1": false} {
		if publicAddr(netip.MustParseAddr(a)) != want {
			t.Errorf("publicAddr(%s) = %v", a, !want)
		}
	}
}

func TestRenewAt(t *testing.T) {
	nb := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	leaf := &x509.Certificate{NotBefore: nb, NotAfter: nb.Add(160 * time.Hour)}
	if got, want := renewAt(leaf), nb.Add(80*time.Hour); !got.Equal(want) {
		t.Fatalf("renewAt = %v, want %v", got, want)
	}
}

// a saved certificate for another address (the server moved) is not served
func TestLoadRejectsOtherIP(t *testing.T) {
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("203.0.113.5")}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c := &ipCert{ip: netip.MustParseAddr("203.0.113.5"), dir: dir}
	if err := c.save([][]byte{der}, key); err != nil {
		t.Fatal(err)
	}
	if err := (&ipCert{ip: netip.MustParseAddr("203.0.113.5"), dir: dir}).load(); err != nil {
		t.Fatalf("same address: %v", err)
	}
	other := &ipCert{ip: netip.MustParseAddr("203.0.113.6"), dir: dir}
	b, _ := os.ReadFile(c.certFile())
	os.WriteFile(other.certFile(), b, 0o600)
	if err := other.load(); err == nil {
		t.Fatal("certificate for another address was loaded")
	}
}

func TestChallengeHandler(t *testing.T) {
	c := &ipCert{}
	c.tokens.Store("tok", "tok.thumb")
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusMovedPermanently) })
	h := c.HTTPHandler(next)
	for path, want := range map[string]int{"/.well-known/acme-challenge/tok": 200, "/.well-known/acme-challenge/x": 404, "/": 301} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
}

func TestACMEBackoff(t *testing.T) {
	limited := func(after string) *http.Response {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {after}}}
	}
	if d := acmeBackoff(1, nil, limited("30000")); d != 0 {
		t.Errorf("long rate limit retried after %v", d)
	}
	if d := acmeBackoff(1, nil, limited(time.Now().Add(9*time.Hour).UTC().Format(http.TimeFormat))); d != 0 {
		t.Errorf("rate limit with a date retried after %v", d)
	}
	if d := acmeBackoff(1, nil, limited("20")); d != 20*time.Second {
		t.Errorf("short rate limit retried after %v, want the 20 s asked for", d)
	}
	if d := acmeBackoff(1, nil, &http.Response{StatusCode: 503, Header: http.Header{"Retry-After": {"5"}}}); d != 5*time.Second {
		t.Errorf("503 with Retry-After retried after %v, want 5s", d)
	}
	if d := acmeBackoff(9, nil, &http.Response{StatusCode: 503}); d != 10*time.Second {
		t.Errorf("server error backoff %v, want 10s", d)
	}
}

// a test CA's certificate lives apart from the real one's, so switching CA never serves the test chain
func TestCertFilePerCA(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.5")
	real := (&ipCert{ip: ip, dir: "/d", caURL: acme.LetsEncryptURL}).certFile()
	test := (&ipCert{ip: ip, dir: "/d", caURL: "https://localhost:14000/dir"}).certFile()
	if real != "/d/ip-203.0.113.5.pem" || test == real {
		t.Fatalf("real %s, test %s", real, test)
	}
}

// an issued certificate is served even when the disk refuses the copy
func TestSaveServesWhenDiskFails(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("203.0.113.5")}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	dir := t.TempDir()
	os.WriteFile(dir+"/file", nil, 0o600)
	c := &ipCert{ip: netip.MustParseAddr("203.0.113.5"), dir: dir + "/file/certs", logger: log.New(io.Discard, "", 0)}
	if err := c.save([][]byte{der}, key); err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetCertificate(nil); err != nil || got == nil {
		t.Fatalf("not served after a failed write: %v", err)
	}
}
