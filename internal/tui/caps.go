package tui

import (
	"os"
	"strconv"
	"strings"

	"acpprod/internal/genui"
)

// DetectCaps computes the client capability set locally from the terminal
// environment and explicit overrides. Nothing here can be declared by a model.
func DetectCaps(opts Options, isTTY bool) genui.Caps {
	width := opts.Width
	if width <= 0 {
		if v := strings.TrimSpace(os.Getenv("COLUMNS")); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				width = n
			}
		}
	}
	if width <= 0 && isTTY {
		for _, f := range []*os.File{os.Stdin, os.Stdout} {
			if w, ok := ttyWidth(f); ok && w > 0 {
				width = w
				break
			}
		}
	}
	if width <= 0 {
		if isTTY {
			width = 100
		} else {
			width = 80
		}
	}
	height := 24
	interactive := isTTY && !opts.Once
	if opts.ForceInteractive {
		interactive = true
	}
	color := isTTY && os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == ""
	switch strings.ToLower(opts.Color) {
	case "always":
		color = true
	case "never":
		color = false
	}
	unicodeOK := strings.Contains(strings.ToUpper(os.Getenv("LC_ALL")+os.Getenv("LANG")+os.Getenv("LC_CTYPE")), "UTF-8") ||
		strings.Contains(strings.ToLower(os.Getenv("LC_ALL")+os.Getenv("LANG")+os.Getenv("LC_CTYPE")), "utf8")
	switch strings.ToLower(opts.Unicode) {
	case "always":
		unicodeOK = true
	case "never":
		unicodeOK = false
	}
	caps := genui.Caps{
		SchemaVersions: []int{genui.SchemaVersion},
		ComponentKinds: []string{"Grid", "Section", "Metric", "Table", "List", "KeyValue", "Chart", "Text", "Button", "OpenUI"},
		Width:          width,
		Height:         height,
		Interactive:    interactive,
		Color:          color,
		Unicode:        unicodeOK,
		TrustedBridge:  opts.TrustedBridge != "",
	}
	if interactive {
		caps.AvailableCommands = []string{"approval.decide"}
	} else {
		caps.AvailableCommands = []string{}
	}
	return caps
}
