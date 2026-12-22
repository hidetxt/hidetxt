package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPages(t *testing.T) {
	e := newEnv(t)
	pages, err := Pages(Site{Name: "HideTXT", Home: "https://hidetxt.com/", Version: "test", Parent: "https://hidetxt.com",
		FooterLinks: ParseLinks("Source=https://github.com/hidetxt/hidetxt;Bad=javascript:alert(1)")})
	if err != nil {
		t.Fatal(err)
	}
	e.app.Pages = pages
	e.app.FrameAncestors = "https://hidetxt.com"
	e.h = e.app.Handler()
	for path, want := range map[string]string{
		"/":                         "data-form",
		"/?embed=1":                 `data-parent="https://hidetxt.com"`,
		"/new?embed=1":              `data-parent="https://hidetxt.com"`,
		"/new":                      "data-form",
		"/n/AAAAAAAAAAAAAAAAAAAAAA": "data-reveal",
		"/s/AAAAAAAAAAAAAAAAAAAAAA": "data-refresh",
		"/assets/crypto.mjs":        "export async function seal",
		"/assets/app.css":           "font-face",
	} {
		w := e.do("GET", path, nil, "")
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d, missing %q", path, w.Code, want)
		}
		if strings.Contains(body, "<script>") || strings.Contains(body, " style=") || strings.Contains(body, "javascript:") {
			t.Errorf("%s: inline script, style or js link", path)
		}
	}
	// only the empty form may sit in a shared cache; note and status pages, the API and unknown paths never
	for path, want := range map[string]string{
		"/":                         "public, max-age=0, s-maxage=86400",
		"/new?embed=1":              "public, max-age=0, s-maxage=86400",
		"/n/AAAAAAAAAAAAAAAAAAAAAA": "no-store",
		"/s/AAAAAAAAAAAAAAAAAAAAAA": "no-store",
		"/health":                   "no-store",
		"/nope":                     "no-store",
	} {
		if got := e.do("GET", path, nil, "").Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control %q, want %q", path, got, want)
		}
	}
	if strings.Contains(e.do("GET", "/?embed=1", nil, "").Body.String(), `class="hdr"`) {
		t.Error("embed shows the header")
	}
	// one host for site and app: the composer reports its height to its own origin
	self, err := Pages(Site{Name: "HideTXT", Home: "/", Version: "test", Parent: "self"})
	if err != nil {
		t.Fatal(err)
	}
	e.app.Pages = self
	e.app.FrameAncestors = "self"
	e.h = e.app.Handler()
	if body := e.do("GET", "/new?embed=1", nil, "").Body.String(); !strings.Contains(body, `data-parent="self"`) {
		t.Error("self: no data-parent")
	}
	e.app.Pages = pages
	e.app.FrameAncestors = "https://hidetxt.com"
	e.h = e.app.Handler()
	ref := e.do("POST", "/api/v1/notes/AAAAAAAAAAAAAAAAAAAAAA/open", map[string]any{}, "").Body.String()
	for _, p := range []string{"/nope", "/assets/", "/assets/missing.js", "/n/", "/new/"} {
		if w := e.do("GET", p, nil, ""); w.Code != 404 || w.Body.String() != ref {
			t.Errorf("%s: %d %q", p, w.Code, w.Body)
		}
	}
}

func TestSiteChrome(t *testing.T) {
	for _, full := range []bool{true, false} {
		e := newEnv(t)
		pages, err := Pages(Site{Name: "HideTXT", Home: "/", Version: "test+abc1234", Parent: "self", SiteChrome: full})
		if err != nil {
			t.Fatal(err)
		}
		e.app.Pages = pages
		e.h = e.app.Handler()
		for _, path := range []string{"/new", "/n/AAAAAAAAAAAAAAAAAAAAAA", "/s/AAAAAAAAAAAAAAAAAAAAAA"} {
			body := e.do("GET", path, nil, "").Body.String()
			site := strings.Contains(body, `class="ftr__grid"`) && strings.Contains(body, `href="/privnote-alternative/"`) &&
				strings.Contains(body, "menu-btn") && strings.Contains(body, fmt.Sprintf("© %d HideTXT", time.Now().Year())) &&
				strings.Contains(body, `class="ftr__ver" href="https://github.com/hidetxt/hidetxt/releases">vtest</a>`)
			if site != full || strings.Contains(body, "{{") || strings.Contains(body, "ftr--app") == full {
				t.Errorf("site chrome %v, %s: wrong header or footer", full, path)
			}
		}
		// the short chrome of self-hosted installs: GitHub and a new-note button, the credit with the version, the three lines
		short := e.do("GET", "/new", nil, "").Body.String()
		for _, want := range []string{`aria-label="HideTXT on GitHub"`, `href="/new">New secret</a>`, `>Powered by HideTXT</a>`, `Version test`, `class="howto"`} {
			if strings.Contains(short, want) == full {
				t.Errorf("site chrome %v: /new has %s = %v", full, want, full)
			}
		}
		if note := e.do("GET", "/n/AAAAAAAAAAAAAAAAAAAAAA", nil, "").Body.String(); strings.Contains(note, `class="howto"`) {
			t.Errorf("site chrome %v: the note page shows the form's explainer", full)
		}
		if body := e.do("GET", "/new", nil, ""); strings.Count(body.Body.String(), "<h1") != 1 {
			t.Errorf("site chrome %v: /new needs exactly one h1", full)
		}
		if body := e.do("GET", "/new?embed=1", nil, "").Body.String(); strings.Contains(body, "<header") || strings.Contains(body, "<footer") || strings.Contains(body, "<h1") || strings.Contains(body, "howto") {
			t.Errorf("site chrome %v: embed shows a header, footer or explainer", full)
		}
	}
}

func TestAssetsRevalidate(t *testing.T) {
	e := newEnv(t)
	pages, err := Pages(Site{Name: "HideTXT", Home: "/", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	e.app.Pages = pages
	e.h = e.app.Handler()
	w := e.do("GET", "/assets/common.js", nil, "")
	tag := w.Header().Get("ETag")
	// a deploy must reach browsers at once: no max-age without a way to revalidate
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-cache") || !strings.HasPrefix(tag, `"`) {
		t.Fatalf("headers: %d %q %q", w.Code, w.Header().Get("Cache-Control"), tag)
	}
	req := httptest.NewRequest("GET", "/assets/common.js", nil)
	req.Header.Set("If-None-Match", tag)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("revalidation: %d", rec.Code)
	}
	if other := e.do("GET", "/assets/app.css", nil, "").Header().Get("ETag"); other == tag {
		t.Fatal("two files share an ETag")
	}
}
