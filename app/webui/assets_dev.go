//go:build !appassets

package webui

import "io/fs"

// assetsFS is empty unless the binary is built with -tags appassets after
// scripts/build-app.sh has copied webui/dist into app/webui/dist. The
// integrated app reports a clear 503 instead of silently serving stale or
// missing UI assets.
func assetsFS() (fs.FS, bool) {
	return nil, false
}
