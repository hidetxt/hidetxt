package web

import (
	"strings"
	"testing"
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
	if strings.Contains(e.do("GET", "/?embed=1", nil, "").Body.String(), `class="hdr"`) {
		t.Error("embed shows the header")
	}
	ref := e.do("POST", "/api/v1/notes/AAAAAAAAAAAAAAAAAAAAAA/open", map[string]any{}, "").Body.String()
	for _, p := range []string{"/nope", "/assets/", "/assets/missing.js", "/n/"} {
		if w := e.do("GET", p, nil, ""); w.Code != 404 || w.Body.String() != ref {
			t.Errorf("%s: %d %q", p, w.Code, w.Body)
		}
	}
}
