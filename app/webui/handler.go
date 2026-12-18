// Package webui serves the embedded ACP Prod WebUI as a same-origin surface.
package webui

import (
	"bytes"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

var zeroTime time.Time

const (
	contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'"
	indexCacheControl     = "no-cache"
	assetCacheControl     = "public, max-age=31536000, immutable"
)

// NewHandler serves the embedded SPA. When the binary was built without
// assets, it returns 503 with a build hint.
func NewHandler() http.Handler {
	fsys, ok := assetsFS()
	return handlerFor(fsys, ok)
}

// UnavailableHandler is the explicit no-assets handler. Tests use it so the
// "a0 must stay green before and after scripts/build-app.sh" guarantee does not
// depend on whether app/webui/dist happens to be staged in the workspace.
func UnavailableHandler() http.Handler {
	return handlerFor(nil, false)
}

// Available reports whether this binary embeds the UI assets.
func Available() bool {
	_, ok := assetsFS()
	return ok
}

func handlerFor(fsys fs.FS, ok bool) http.Handler {
	if !ok || fsys == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			setSecurityHeaders(w)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("WebUI assets are not embedded in this build. Run scripts/build-app.sh (produces ./app/dist/app), or stage webui/dist into app/webui/dist and rebuild with `go build ./app`.\n"))
		})
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || name == "." {
			name = "index.html"
		}
		if strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}

		// Hashed build assets are immutable and must not fall back to index.html.
		if strings.HasPrefix(name, "assets/") {
			serveFile(w, r, fsys, name, false)
			return
		}
		if fileExists(fsys, name) {
			serveFile(w, r, fsys, name, name == "index.html")
			return
		}
		// SPA routes are extensionless; unknown files stay 404.
		if path.Ext(name) != "" {
			http.NotFound(w, r)
			return
		}
		serveFile(w, r, fsys, "index.html", true)
	})
}

func serveFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, isIndex bool) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if isIndex {
		w.Header().Set("Cache-Control", indexCacheControl)
	} else {
		w.Header().Set("Cache-Control", assetCacheControl)
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, name, zeroTime, bytes.NewReader(data))
}

func fileExists(fsys fs.FS, name string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
}
