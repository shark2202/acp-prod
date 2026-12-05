//go:build appassets

package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

func assetsFS() (fs.FS, bool) {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, false
	}
	return sub, true
}
