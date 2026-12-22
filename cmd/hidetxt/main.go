package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hidetxt/hidetxt/internal/store"
	"github.com/hidetxt/hidetxt/internal/web"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

var version = "dev"

// env lets every flag come from HIDETXT_<NAME> as well, for the systemd unit.
func env(name, def string) string {
	// an empty value counts as unset, so HIDETXT_LISTEN= does not mean "all interfaces, port 80"
	if v := os.Getenv("HIDETXT_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))); v != "" {
		return v
	}
	return def
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "dns" {
		dnsCmd(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "stats" {
		stats(os.Args[2:])
		return
	}
	fs := flag.NewFlagSet("hidetxt", flag.ExitOnError)
	listen := fs.String("listen", env("listen", "127.0.0.1:8080"), "address to listen on (ignored with --domain)")
	domain := fs.String("domain", env("domain", ""), "serve HTTPS for this name, or for this public IP address, on ports 443 and 80 with a Let's Encrypt certificate")
	caURL := fs.String("acme-directory", env("acme-directory", acme.LetsEncryptURL), "ACME directory that issues the certificate")
	data := fs.String("data", env("data", "/var/lib/hidetxt"), "data directory")
	trusted := fs.String("trusted-proxies", env("trusted-proxies", ""), "comma-separated CIDRs whose client-IP header is believed")
	ipHeader := fs.String("client-ip-header", env("client-ip-header", "X-Real-IP"), "header carrying the client address from a trusted proxy")
	frame := fs.String("frame-ancestors", env("frame-ancestors", ""), "origin allowed to embed the composer, e.g. https://example.com, or self when a site on the same host frames /new")
	capDef := int64(2048)
	if v := env("storage-cap-mb", ""); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			log.Fatalf("HIDETXT_STORAGE_CAP_MB: want a positive number of MB")
		}
		capDef = n
	}
	capMB := fs.Int64("storage-cap-mb", capDef, "total size of live notes, in MB")
	home := fs.String("home", env("home", "/"), "where the logo links to")
	header := fs.String("header-links", env("header-links", ""), "Label=URL;Label=URL")
	chromeDef, err := strconv.ParseBool(env("site-chrome", "false"))
	if err != nil {
		log.Fatalf("HIDETXT_SITE_CHROME: want 1 or 0")
	}
	siteChrome := fs.Bool("site-chrome", chromeDef, "show the hidetxt.com header and footer (for the hosted service)")
	footer := fs.String("footer-links", env("footer-links", "Source code=https://github.com/hidetxt/hidetxt"), "Label=URL;Label=URL")
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	fs.Parse(args)

	logger := log.New(os.Stderr, "", 0)
	ancestors, ok := frameAncestors(*frame)
	if !ok {
		logger.Fatalf("frame-ancestors: want an origin such as https://example.com, or self, got %q", *frame)
	}
	ip, isIP := netip.ParseAddr(*domain)
	if isIP == nil && ip.Zone() != "" {
		logger.Fatalf("domain: %s has a zone; give a plain address", *domain)
	}
	if isIP == nil {
		ip = ip.Unmap()
		// Let's Encrypt refuses private and local addresses; another CA (a test one) may not
		if *caURL == acme.LetsEncryptURL && !publicAddr(ip) {
			logger.Fatalf("domain: %s is not a public address; give the address the internet reaches this server at, or a domain name", ip)
		}
	} else if *domain != "" && !hostName(*domain) {
		logger.Fatalf("domain: want a host name such as notes.example.com, or a public IP address, got %q", *domain)
	}
	// the host part of this server's URLs: an IPv6 address goes in brackets
	urlHost := *domain
	if isIP == nil {
		urlHost = hostPort(ip)
	}
	s, err := store.Open(*data, *capMB<<20)
	if err != nil {
		logger.Fatalf("open database: %v", err)
	}
	defer s.Close()

	app := web.New(s, logger)
	app.Version = version
	// HSTS only when this binary terminates TLS; behind a proxy that is the proxy's call
	app.TLS = *domain != ""
	app.FrameAncestors = ancestors
	for _, c := range strings.Split(*trusted, ",") {
		if c = strings.TrimSpace(c); c != "" {
			p, err := netip.ParsePrefix(c)
			if err != nil {
				logger.Fatalf("trusted-proxies: %v", err)
			}
			app.IP.Trusted = append(app.IP.Trusted, p)
		}
	}
	app.IP.Header = *ipHeader
	pages, err := web.Pages(web.Site{Name: "HideTXT", Home: *home, HeaderLinks: web.ParseLinks(*header),
		FooterLinks: web.ParseLinks(*footer), Version: version, Parent: ancestors, SiteChrome: *siteChrome})
	if err != nil {
		logger.Fatalf("templates: %v", err)
	}
	app.Pages = pages

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if _, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
					logger.Printf("sweep: %v", err)
				}
			}
		}
	}()

	if *domain == "" {
		srv := app.Server(*listen)
		done := shutdown(ctx, srv)
		logger.Printf("hidetxt %s listening on %s", version, *listen)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatal(err)
		}
		<-done
		return
	}

	if isIP == nil {
		serveIP(ctx, app, ip, urlHost, filepath.Join(*data, "certs"), *caURL, logger)
		return
	}

	// certificates live next to the database, so one directory holds all state
	m := &autocert.Manager{
		Client:     &acme.Client{DirectoryURL: *caURL, RetryBackoff: acmeBackoff},
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(*domain),
		Cache:      autocert.DirCache(filepath.Join(*data, "certs")),
	}
	// the server's own error log is off (it carries client addresses), so certificate failures are reported here
	var lastCertErr time.Time
	var certMu sync.Mutex
	report := func(err error) {
		certMu.Lock()
		defer certMu.Unlock()
		if time.Since(lastCertErr) > time.Minute {
			lastCertErr = time.Now()
			logger.Printf("certificate for %s: %v", *domain, err)
		}
	}
	srv := app.Server(":443")
	srv.TLSConfig = m.TLSConfig()
	srv.TLSConfig.GetCertificate = func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		c, err := m.GetCertificate(h)
		if err != nil && strings.EqualFold(h.ServerName, *domain) {
			report(err)
		}
		return c, err
	}
	// Issuing takes longer than the 5 s a handshake may last, so the certificate is fetched at start, not by the
	// first visitor. The hello asks for the ECDSA certificate browsers get.
	go func() {
		hello := &tls.ClientHelloInfo{ServerName: *domain, SupportedCurves: []tls.CurveID{tls.CurveP256},
			SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
			CipherSuites:     []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}}
		for wait := 2 * time.Minute; ; wait = min(2*wait, 30*time.Minute) {
			_, err := m.GetCertificate(hello)
			if err == nil {
				logger.Printf("certificate for %s ready", *domain)
				return
			}
			report(err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
	plain := web.HTTPServer(":80", m.HTTPHandler(web.HTTPSRedirect(*domain)))
	done := shutdown(ctx, srv, plain)
	go func() {
		if err := plain.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatal(err)
		}
	}()
	logger.Printf("hidetxt %s serving https://%s", version, *domain)
	if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Fatal(err)
	}
	<-done
}

// shutdown stops the servers on a signal; the returned channel closes once they finished their requests.
func shutdown(ctx context.Context, servers ...*http.Server) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, srv := range servers {
			srv.Shutdown(sc)
		}
		close(done)
	}()
	return done
}

// frameAncestors accepts "", "self" (also written 'self' as in CSP) or one http(s) origin: the value is both a CSP
// source and the postMessage target, so anything else would break the frame without an error.
func frameAncestors(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || v == "self" || v == "'self'" {
		return strings.Trim(v, "'"), true
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		strings.TrimSuffix(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(v, " ;,'\"") {
		return "", false
	}
	return u.Scheme + "://" + u.Host, true
}

// hostName accepts a DNS name with a dot, not a URL or an IP address: the certificate is issued for exactly this.
func hostName(d string) bool {
	if len(d) > 253 || !strings.Contains(d, ".") || net.ParseIP(d) != nil {
		return false
	}
	for _, l := range strings.Split(d, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// publicAddr is an address the internet can reach, the only kind a public CA certifies.
func publicAddr(a netip.Addr) bool {
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// carrier NAT, documentation, benchmarking and reserved ranges that IsGlobalUnicast lets through
var nonPublic = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32")}

// serveIP is the --domain path for an IP address: the same two servers, with the IP certificate.
func serveIP(ctx context.Context, app *web.App, ip netip.Addr, urlHost, certs, caURL string, logger *log.Logger) {
	c := &ipCert{ip: ip, dir: certs, caURL: caURL, logger: logger}
	go c.Run(ctx)
	srv := app.Server(":443")
	srv.TLSConfig = &tls.Config{GetCertificate: c.GetCertificate, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
	plain := web.HTTPServer(":80", c.HTTPHandler(web.HTTPSRedirect(urlHost)))
	done := shutdown(ctx, srv, plain)
	go func() {
		if err := plain.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatal(err)
		}
	}()
	logger.Printf("hidetxt %s serving https://%s", version, urlHost)
	if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Fatal(err)
	}
	<-done
}

// stats prints daily totals: notes created, and how the expired ones ended.
func stats(args []string) {
	fs := flag.NewFlagSet("hidetxt stats", flag.ExitOnError)
	data := fs.String("data", env("data", "/var/lib/hidetxt"), "data directory")
	days := fs.Int("days", 30, "number of days to show, today included")
	fs.Parse(args)
	if *days < 1 || fs.NArg() > 0 {
		log.Fatalf("usage: hidetxt stats [--data DIR] [--days N]")
	}
	path := filepath.Join(*data, "hidetxt.db")
	if err := ownedBy(path, os.Geteuid()); err != nil {
		log.Fatal(err)
	}
	s, err := store.OpenExisting(*data)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer s.Close()
	rows, err := s.Counts(context.Background(), *days)
	if err != nil && strings.Contains(err.Error(), "no such table") {
		log.Fatalf("%s is from an older version: restart the service once to upgrade it", path)
	} else if err != nil {
		log.Fatalf("read counts: %v", err)
	}
	writeStats(os.Stdout, rows)
}

// ownedBy refuses another user: as root, SQLite could create a -wal or -shm file the server then cannot open.
func ownedBy(path string, uid int) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("open database: %w (set --data to the service's HIDETXT_DATA)", err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != uid {
		return fmt.Errorf("run as the owner of %s, e.g. sudo -u hidetxt hidetxt stats", path)
	}
	return nil
}

func writeStats(w io.Writer, rows []store.DayCount) {
	line := "%-10s %8d %6d %9d %7d %8d %7d\n"
	fmt.Fprintf(w, "%-10s %8s %6s %9s %7s %8s %7s\n", "day (UTC)", "created", "read", "destroyed", "locked", "expired", "views")
	var t store.DayCount
	for _, r := range rows {
		fmt.Fprintf(w, line, r.Day, r.Created, r.Read, r.Destroyed, r.Locked, r.Expired, r.Views)
		t.Created, t.Read, t.Destroyed, t.Locked, t.Expired, t.Views = t.Created+r.Created, t.Read+r.Read,
			t.Destroyed+r.Destroyed, t.Locked+r.Locked, t.Expired+r.Expired, t.Views+r.Views
	}
	fmt.Fprintf(w, line, "total", t.Created, t.Read, t.Destroyed, t.Locked, t.Expired, t.Views)
	fmt.Fprintln(w, "created: on the day of creation. read, destroyed, locked, expired (views still left) and views:")
	fmt.Fprintf(w, "on the day the expired record was deleted, never at the time of reading. Kept %d days.\n", store.CountsKeptDays)
}
