package webui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func testFS() fs.FS {
	return fstest.MapFS{
		"index.html":     {Data: []byte("<!doctype html><title>ACP Prod WebUI</title>")},
		"assets/app.js":  {Data: []byte("console.log('ui')")},
		"assets/app.css": {Data: []byte("body{color:red}")},
	}
}

func TestHandlerServesIndexAndSpaFallback(t *testing.T) {
	h := handlerFor(testFS(), true)
	for _, path := range []string{"/", "/sessions/sess_1", "/sessions/sess_1?x=1"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "ACP Prod WebUI") {
			t.Fatalf("%s did not serve index: %q", path, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != indexCacheControl {
			t.Fatalf("%s cache-control=%q want %q", path, got, indexCacheControl)
		}
		if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatalf("%s missing CSP", path)
		}
	}
}

func TestHandlerServesImmutableAssets(t *testing.T) {
	rec := httptest.NewRecorder()
	handlerFor(testFS(), true).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("content-type=%q", rec.Header().Get("Content-Type"))
	}
	if got := rec.Header().Get("Cache-Control"); got != assetCacheControl {
		t.Fatalf("cache-control=%q want %q", got, assetCacheControl)
	}
}

func TestHandlerDoesNotFallbackForMissingAssets(t *testing.T) {
	for _, path := range []string{"/assets/missing.js", "/missing.png"} {
		rec := httptest.NewRecorder()
		handlerFor(testFS(), true).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status=%d want 404", path, rec.Code)
		}
	}
}

func TestHandlerRejectsWrites(t *testing.T) {
	rec := httptest.NewRecorder()
	handlerFor(testFS(), true).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("allow=%q", got)
	}
}

func TestHandlerSupportsHead(t *testing.T) {
	rec := httptest.NewRecorder()
	handlerFor(testFS(), true).ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD body=%q", rec.Body.String())
	}
}

func TestHandlerWithoutAssetsFailsClosed(t *testing.T) {
	rec := httptest.NewRecorder()
	handlerFor(nil, false).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "build-app.sh") {
		t.Fatalf("missing build hint: %q", rec.Body.String())
	}
}

func TestHandlerDoesNotEscapeRoot(t *testing.T) {
	rec := httptest.NewRecorder()
	handlerFor(testFS(), true).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/../../etc/passwd", nil))
	// The path is cleaned to a SPA route, never an OS file.
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "root:") {
		t.Fatal("served /etc/passwd")
	}
}
