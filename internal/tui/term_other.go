//go:build !darwin && !linux

package tui

import "os"

type termState struct{}

func enterCbreak(*os.File) *termState  { return nil }
func restoreTerm(*os.File, *termState) {}
func ttyWidth(*os.File) (int, bool)    { return 0, false }
