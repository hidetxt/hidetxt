package web

import (
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/hidetxt/hidetxt/internal/store"
)

type App struct {
	Store   *store.Store
	IP      ClientIP
	Limits  *Limiter
	Uploads *Slots
	Log     *log.Logger
	Version string
	// FrameAncestors may embed the composer page: an origin such as "https://example.com", or "self"
	// when the site and the app share one host; empty forbids framing
	FrameAncestors string
	Pages          http.Handler // composer, note and status pages plus assets; nil serves none
	TLS            bool         // the binary terminates TLS itself, so HSTS is ours to send
}

func New(s *store.Store, logger *log.Logger) *App {
	return &App{Store: s, Limits: NewLimiter(), Uploads: NewSlots(uploadSlots, 64), Log: logger, IP: ClientIP{Header: "X-Real-IP"}}
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/notes", a.create)
	mux.HandleFunc("POST /api/v1/notes/{id}/meta", a.small(a.meta))
	mux.HandleFunc("POST /api/v1/notes/{id}/open", a.small(a.open))
	mux.HandleFunc("POST /api/v1/notes/{id}/status", a.small(a.status))
	mux.HandleFunc("POST /api/v1/notes/{id}/destroy", a.small(a.destroy))
	mux.HandleFunc("GET /health", a.health)
	if a.Pages != nil {
		pages := a.Pages
		mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// assets are fixed files in the binary; limiting them only breaks pages behind a shared address
			if !strings.HasPrefix(r.URL.Path, "/assets/") && a.limited(w, r, rule{"page", 120, minute}) {
				return
			}
			pages.ServeHTTP(w, r)
		}))
	}
	return a.headers(a.recover(a.only(mux)))
}

// only answers anything the mux does not route with the same bare 404, never echoing the path.
// An unclean path would get ServeMux's redirect, which repeats the note id in Location.
func (a *App) only(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "" || p[0] != '/' || path.Clean(p) != p && !(strings.HasSuffix(p, "/") && path.Clean(p)+"/" == p) {
			notFound(w)
			return
		}
		if _, pattern := mux.Handler(r); pattern == "" {
			notFound(w)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *App) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				a.Log.Printf("panic in handler")
				writeErr(w, http.StatusInternalServerError, "internal", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
	"connect-src 'self'; form-action 'none'; base-uri 'none'; manifest-src 'self'"

func (a *App) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		ancestors := "'none'"
		// only the composer may sit in a frame, and only on the configured site
		if (r.URL.Path == "/" || r.URL.Path == "/new") && a.FrameAncestors != "" {
			ancestors = a.FrameAncestors
			if ancestors == "self" {
				ancestors = "'self'"
			}
		} else {
			h.Set("X-Frame-Options", "DENY")
		}
		h.Set("Content-Security-Policy", csp+"; frame-ancestors "+ancestors)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), browsing-topics=(), clipboard-write=(self)")
		h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		if !strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "no-store")
		}
		if a.TLS {
			// not includeSubDomains: on an apex domain that would bind every other host of the operator
			h.Set("Strict-Transport-Security", "max-age=63072000")
		}
		next.ServeHTTP(w, r)
	})
}

// Server wraps the handler with the timeouts that keep stalled uploads from holding memory.
func (a *App) Server(addr string) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
		// Go's own server log writes client addresses
		ErrorLog: log.New(discard{}, "", 0),
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// HTTPSRedirect sends plain HTTP to https://domain. The Host header is not used, so it cannot point
// the redirect elsewhere, and an unclean path (//host, backslashes) goes to the root.
func HTTPSRedirect(domain string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "" || p[0] != '/' || strings.HasPrefix(p, "//") || strings.ContainsRune(p, '\\') {
			p = "/"
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "https://"+domain+p, http.StatusMovedPermanently)
	})
}

// HTTPServer is the port 80 server next to a TLS one: ACME challenges and the redirect only.
func HTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          log.New(discard{}, "", 0),
	}
}
