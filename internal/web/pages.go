package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"html/template"
	"io/fs"
	"net/http"
	"strings"
	"time"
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
	Parent      string // origin that embeds the composer, or "self"; it alone gets the height messages
	// SiteChrome shows the header and footer of the HideTXT site (ui/chrome.html) instead of the short ones
	SiteChrome bool
}

var icons = map[string]string{
	"lock":   `<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>`,
	"clock":  `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`,
	"flame":  `<path d="M12 21c-3.9 0-7-2.8-7-6.6 0-3.1 2-5.2 3.6-7 .5 1.8 1.6 3 2.9 3.4C11.2 7 12.6 4.6 15 3c-.4 3 1.3 4.6 2.6 6.2 1 1.3 1.4 2.7 1.4 4.2 0 4.4-3.1 7.6-7 7.6z"/>`,
	"key":    `<circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.7 12.3L20 3M16.5 6.5l2.5 2.5M14 9l2 2"/>`,
	"bell":   `<path d="M6 16V11a6 6 0 0 1 12 0v5l1.5 2h-15z"/><path d="M10 20.5a2 2 0 0 0 4 0"/>`,
	"file":   `<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M9 13h6M9 17h4"/>`,
	"copy":   `<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>`,
	"qr":     `<rect x="4" y="4" width="6" height="6" rx="1"/><rect x="14" y="4" width="6" height="6" rx="1"/><rect x="4" y="14" width="6" height="6" rx="1"/><path d="M14 14h2v2h-2zM18 14h2M14 18h2M18 18h2v2"/>`,
	"eye":    `<path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="2.8"/>`,
	"eyeoff": `<path d="M3 3l18 18M10.6 6.1c.5-.1.9-.1 1.4-.1 6 0 9.5 6 9.5 6a17 17 0 0 1-3.1 3.7M6.6 6.6C4 8.3 2.5 12 2.5 12S6 18.5 12 18.5c1.7 0 3.2-.5 4.5-1.2M9.9 9.9a2.8 2.8 0 0 0 4.2 4.2"/>`,
	"share":  `<path d="M12 3v12M7.5 7.5L12 3l4.5 4.5"/><path d="M5 12v7a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-7"/>`,
	"shield": `<path d="M12 3l7 3v5c0 4.5-3 8.3-7 10-4-1.7-7-5.5-7-10V6z"/><path d="M9 12l2 2 4-4"/>`,
	"code":   `<path d="M8 8l-4 4 4 4M16 8l4 4-4 4M13.5 5l-3 14"/>`,
	"check":  `<path d="M5 12.5l4.5 4.5L19 7.5"/>`,
	"send":   `<path d="M22 2L11 13"/><path d="M22 2l-7 20-4-9-9-4z"/>`,
	"plus":   `<path d="M12 5v14M5 12h14"/>`,
	"dice":   `<rect x="4" y="4" width="16" height="16" rx="3"/><circle cx="8.5" cy="8.5" r=".9"/><circle cx="15.5" cy="8.5" r=".9"/><circle cx="12" cy="12" r=".9"/><circle cx="8.5" cy="15.5" r=".9"/><circle cx="15.5" cy="15.5" r=".9"/>`,
	"info":   `<circle cx="12" cy="12" r="9"/><path d="M12 8v5M12 16.5v.01"/>`,
	"drop":   `<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M12 11v6M9 14l3 3 3-3"/>`,
	"logo":   `<rect x="4.5" y="10.5" width="15" height="10" rx="2.5"/><path d="M8 10.5V8a4 4 0 0 1 8 0v2.5"/><path d="M9 15.5h6"/>`,
	"github": `<path d="M12 .5a11.5 11.5 0 0 0-3.64 22.41c.58.1.79-.25.79-.56v-2c-3.2.7-3.88-1.37-3.88-1.37-.52-1.33-1.28-1.69-1.28-1.69-1.05-.72.08-.7.08-.7 1.16.08 1.77 1.19 1.77 1.19 1.03 1.77 2.7 1.26 3.36.96.1-.75.4-1.26.73-1.55-2.55-.29-5.24-1.28-5.24-5.69 0-1.26.45-2.29 1.19-3.1-.12-.29-.52-1.46.11-3.05 0 0 .97-.31 3.17 1.18a11 11 0 0 1 5.77 0c2.2-1.49 3.17-1.18 3.17-1.18.63 1.59.23 2.76.11 3.05.74.81 1.19 1.84 1.19 3.1 0 4.42-2.7 5.4-5.26 5.68.41.36.78 1.06.78 2.14v3.17c0 .31.21.67.8.56A11.5 11.5 0 0 0 12 .5Z"/>`,
}

func icon(name string) template.HTML {
	// the GitHub mark is a filled shape, the rest are outlines
	if name == "github" {
		return template.HTML(`<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">` + icons[name] + `</svg>`)
	}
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
	// Inline is the form alone, for a site page on the same host that loads compose.js itself
	Inline bool
	Year   int
	// Release is the version without the build suffix ("0.15.3+abc1234" -> "0.15.3"), for the site footer
	Release string
}

func templates() (*template.Template, error) {
	return template.New("").Funcs(template.FuncMap{"icon": icon}).ParseFS(uiFS, "ui/*.html")
}

// ComposerHTML is the form for the site's home page, which serves it inline instead of framing /new.
func ComposerHTML() (string, error) {
	tpl, err := templates()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	err = tpl.ExecuteTemplate(&b, "composer", pageData{Site: Site{Name: "HideTXT"}, Inline: true})
	return b.String(), err
}

// Pages serves the composer, note and status pages and their assets.
func Pages(site Site) (http.Handler, error) {
	tpl, err := templates()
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
			d.Year = time.Now().Year()
			d.Release, _, _ = strings.Cut(site.Version, "+")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := tpl.ExecuteTemplate(w, name, d); err != nil {
				http.Error(w, "", http.StatusInternalServerError)
			}
		}
	}
	mux := http.NewServeMux()
	form := render("compose", pageData{Title: "Send a one-time secret", Script: "compose.js",
		Description: "Encrypted in your browser, readable once, then deleted."})
	// the composer is the same empty form for everyone: a shared cache may keep it a day, the deploy purges it
	compose := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=0, s-maxage=86400")
		form.ServeHTTP(w, r)
	})
	mux.Handle("GET /{$}", compose)
	// where the composer lives when a site owns "/" on the same host
	mux.Handle("GET /new", compose)
	mux.Handle("GET /n/{id}", render("note", pageData{Title: "You've received a secret note", Script: "note.js",
		Description: "An encrypted note you can read once. Nothing is shown or deleted until you open it and press “Read and destroy note”."}))
	mux.Handle("GET /s/{id}", render("status", pageData{Title: "Was your secret note read?", Script: "status.js",
		Description: "Private status of a one-time note."}))
	// the file names carry no version, so browsers revalidate each time and get a 304 until a deploy changes the file
	etags := map[string]string{}
	err = fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		etags[name] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	if err != nil {
		return nil, err
	}
	files := http.StripPrefix("/assets/", http.FileServerFS(assets))
	mux.Handle("GET /assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// no directory listings, and a missing file gets the same 404 as everything else
		name := strings.TrimPrefix(r.URL.Path, "/assets/")
		if st, err := fs.Stat(assets, name); err != nil || st.IsDir() {
			notFound(w)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", etags[name])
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
