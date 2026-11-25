package web

import (
	"strings"
	"testing"
)

func TestUncleanPathsAreNotRedirected(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"//api/v1/notes/AAAAAAAAAAAAAAAAAAAAAA/open", "/api/v1/notes/./AAAAAAAAAAAAAAAAAAAAAA/open", "/api/v1//notes"} {
		w := e.do("POST", p, map[string]any{}, "")
		if w.Code != 404 || w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "AAAA") {
			t.Errorf("%s: %d %q %q", p, w.Code, w.Header().Get("Location"), w.Body)
		}
	}
}
