package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPSRedirect(t *testing.T) {
	h := HTTPSRedirect("notes.example.com")
	cases := map[string]string{
		"/":                "https://notes.example.com/",
		"/n/abc":           "https://notes.example.com/n/abc",
		"//evil.example/x": "https://notes.example.com/",
		"/a\\b":            "https://notes.example.com/",
		"/x?q=1":           "https://notes.example.com/x",
	}
	for in, want := range cases {
		r := httptest.NewRequest("GET", "http://ignored"+in, nil)
		r.Host = "evil.example"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, want %q", in, w.Code, w.Header().Get("Location"), want)
		}
	}
}
