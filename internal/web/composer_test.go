package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The hidetxt.com home page serves the form inline from a generated copy; HIDETXT_UPDATE=1 rewrites it.
func TestSiteComposerFresh(t *testing.T) {
	site := filepath.Join("..", "..", "..", "site")
	// the HideTXT site, not any folder that happens to be called site next to a clone of the app alone
	if _, err := os.Stat(filepath.Join(site, "app", "generated")); err != nil {
		t.Skip("no HideTXT site next to the app")
	}
	path := filepath.Join(site, "app", "generated", "composer.html")
	html, err := ComposerHTML()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HIDETXT_UPDATE") == "1" {
		if err := os.WriteFile(path, []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != html {
		t.Fatalf("%s is stale: run HIDETXT_UPDATE=1 go test ./internal/web -run SiteComposerFresh", path)
	}
}

func TestComposerInline(t *testing.T) {
	html, err := ComposerHTML()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<h1", "<header", "<footer", "<html", "<script", "embed", "note-wrap"} {
		if strings.Contains(html, bad) {
			t.Errorf("inline composer has %q", bad)
		}
	}
	for _, want := range []string{`class="cform inline"`, `id="compose"`, "data-form", "data-link", "data-sticky"} {
		if !strings.Contains(html, want) {
			t.Errorf("inline composer misses %q", want)
		}
	}
}
