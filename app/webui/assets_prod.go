package webui

import (
	"embed"
	"io/fs"
)

// dist is staged by scripts/build-app.sh (webui/dist copied into app/webui/dist).
// A clean checkout only carries .gitkeep, so the build succeeds everywhere and
// Available reports false until real assets are staged. Embedding is the default
// (no build tag needed); -tags appassets remains accepted for compatibility.
//
//go:embed all:dist
var embedded embed.FS

func assetsFS() (fs.FS, bool) {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}
