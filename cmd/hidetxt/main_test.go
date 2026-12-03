package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hidetxt/hidetxt/internal/store"
)

func TestFrameAncestors(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "self": "self", "'self'": "self", "https://hidetxt.com": "https://hidetxt.com",
		"https://hidetxt.com/": "https://hidetxt.com", "http://localhost:3000": "http://localhost:3000",
	} {
		if got, ok := frameAncestors(in); !ok || got != want {
			t.Errorf("frameAncestors(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"hidetxt.com", "https://hidetxt.com/x", "https://a.com https://b.com", "'none'", "*", "javascript:x", "https://u@a.com"} {
		if _, ok := frameAncestors(bad); ok {
			t.Errorf("frameAncestors(%q) accepted", bad)
		}
	}
}

func TestHostName(t *testing.T) {
	for d, want := range map[string]bool{
		"notes.example.com": true, "a-b.example.co.uk": true, "xn--d1acufc.example": true,
		"localhost": false, "10.0.0.5": false, "https://notes.example.com/": false, "notes.example.com.": false,
		"-a.example.com": false, "a..example.com": false, "notes.example.com:443": false, "": false, "::1": false,
	} {
		if hostName(d) != want {
			t.Errorf("hostName(%q) = %v, want %v", d, !want, want)
		}
	}
}

func TestOwnedBy(t *testing.T) {
	f := filepath.Join(t.TempDir(), "hidetxt.db")
	if err := ownedBy(f, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "--data") {
		t.Fatalf("missing file: %v", err)
	}
	os.WriteFile(f, nil, 0o600)
	if err := ownedBy(f, os.Geteuid()); err != nil {
		t.Fatalf("owner refused: %v", err)
	}
	if err := ownedBy(f, os.Geteuid()+1); err == nil || !strings.Contains(err.Error(), "sudo -u hidetxt") {
		t.Fatalf("other user allowed: %v", err)
	}
}

func TestWriteStats(t *testing.T) {
	var b bytes.Buffer
	writeStats(&b, []store.DayCount{{Day: "2026-11-30", Created: 3}, {Day: "2026-12-01", Read: 1, Expired: 2, Views: 4}})
	lines := strings.Split(b.String(), "\n")
	if !strings.HasPrefix(lines[0], "day (UTC)") || !strings.HasPrefix(lines[3], "total") {
		t.Fatalf("layout:\n%s", b.String())
	}
	if got := strings.Fields(lines[3]); strings.Join(got, " ") != "total 3 1 0 0 2 4" {
		t.Fatalf("total: %v", got)
	}
}
