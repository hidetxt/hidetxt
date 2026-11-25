package web

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:ui
var uiFS embed.FS

// Link is one header or footer entry; self-hosters set them, the defaults point at the project.
type Link struct{ Label, URL string }

// ParseLinks reads "Label=URL;Label=URL".
func ParseLinks(s string) []Link {
	var out []Link
	for _, part := range strings.Split(s, ";") {
		label, url, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && label != "" && (strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "/")) {
			out = append(out, Link{strings.TrimSpace(label), strings.TrimSpace(url)})
		}
	}
	return out
}

type Site struct {
	Name        string
	Home        string // where the logo points; "/" when self-hosted
	HeaderLinks []Link
	FooterLinks []Link
	Version     string
	Parent      string // origin that embeds the composer; it alone gets the height messages
}

var icons = map[string]string{
	"lock":   `<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>`,
	"clock":  `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`,
	"flame":  `<path d="M12 21c-3.9 0-7-2.8-7-6.6 0-3.1 2-5.2 3.6-7 .5 1.8 1.6 3 2.9 3.4C11.2 7 12.6 4.6 15 3c-.4 3 1.3 4.6 2.6 6.2 1 1.3 1.4 2.7 1.4 4.2 0 4.4-3.1 7.6-7 7.6z"/>`,
	"key":    `<circle cx="8" cy="15" r="4"/><path d="M11 12l8-8M16 7l2 2M14 9l2 2"/>`,
	"bell":   `<path d="M6 16V11a6 6 0 0 1 12 0v5l1.5 2h-15z"/><path d="M10 20.5a2 2 0 0 0 4 0"/>`,
	"file":   `<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M9 13h6M9 17h4"/>`,
	"copy":   `<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>`,
	"qr":     `<rect x="4" y="4" width="6" height="6" rx="1"/><rect x="14" y="4" width="6" height="6" rx="1"/><rect x="4" y="14" width="6" height="6" rx="1"/><path d="M14 14h2v2h-2zM18 14h2M14 18h2M18 18h2v2"/>`,
	"eye":    `<path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="2.8"/>`,
	"shield": `<path d="M12 3l7 3v5c0 4.5-3 8.3-7 10-4-1.7-7-5.5-7-10V6z"/><path d="M9 12l2 2 4-4"/>`,
	"code":   `<path d="M8 8l-4 4 4 4M16 8l4 4-4 4M13.5 5l-3 14"/>`,
	"check":  `<path d="M5 12.5l4.5 4.5L19 7.5"/>`,
	"logo":   `<rect x="4.5" y="10.5" width="15" height="10" rx="2.5"/><path d="M8 10.5V8a4 4 0 0 1 8 0v2.5"/><path d="M9 15.5h6"/>`,
}

func icon(name string) template.HTML {
	w := "1.6"
	if name == "check" || name == "logo" {
		w = "2"
	}
	return template.HTML(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="` + w +
		`" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + icons[name] + `</svg>`)
}

type pageData struct {
	Site
	Title, Description, Script string
	Embed                      bool
}

// Pages serves the composer, note and status pages and their assets.
func Pages(site Site) (http.Handler, error) {
	tpl, err := template.New("").Funcs(template.FuncMap{"icon": icon}).ParseFS(uiFS, "ui/*.html")
	if err != nil {
		return nil, err
	}
	assets, err := fs.Sub(uiFS, "ui/assets")
	if err != nil {
		return nil, err
	}
	render := func(name string, d pageData) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			d := d
			d.Site = site
			d.Embed = name == "compose" && r.URL.Query().Get("embed") == "1"
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := tpl.ExecuteTemplate(w, name, d); err != nil {
				http.Error(w, "", http.StatusInternalServerError)
			}
		}
	}
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", render("compose", pageData{Title: "Send a one-time secret", Script: "compose.js",
		Description: "Encrypted in your browser, readable once, then deleted."}))
	mux.Handle("GET /n/{id}", render("note", pageData{Title: "You've received a secret", Script: "note.js",
		Description: "Link previews and chat bots can't open this note: reading needs a click."}))
	mux.Handle("GET /s/{id}", render("status", pageData{Title: "Was your secret read?", Script: "status.js",
		Description: "Private status of a one-time note."}))
	files := http.StripPrefix("/assets/", http.FileServerFS(assets))
	mux.Handle("GET /assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// no directory listings, and a missing file gets the same 404 as everything else
		name := strings.TrimPrefix(r.URL.Path, "/assets/")
		if st, err := fs.Stat(assets, name); err != nil || st.IsDir() {
			notFound(w)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		files.ServeHTTP(w, r)
	}))
	// unknown pages get the same bare 404 as the API
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern == "" {
			notFound(w)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}
