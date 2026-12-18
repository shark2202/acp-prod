//go:build darwin

package tui

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	ioctlTermGet = 0x40487413 // TIOCGETA
	ioctlTermSet = 0x80487414 // TIOCSETA
	ioctlWinsize = 0x40087468 // TIOCGWINSZ
)

type termState struct{ saved syscall.Termios }

// enterCbreak switches a TTY to cbreak mode (single keypress, no echo) and
// returns the previous state for restore.
func enterCbreak(f *os.File) *termState {
	var t syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlTermGet, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return nil
	}
	saved := termState{saved: t}
	t.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlTermSet, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return nil
	}
	return &saved
}

func restoreTerm(f *os.File, st *termState) {
	if st == nil || f == nil {
		return
	}
	syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlTermSet, uintptr(unsafe.Pointer(&st.saved)))
}

func ttyWidth(f *os.File) (int, bool) {
	if f == nil {
		return 0, false
	}
	var ws struct{ Row, Col, X, Y uint16 }
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlWinsize, uintptr(unsafe.Pointer(&ws))); errno != 0 || ws.Col == 0 {
		return 0, false
	}
	return int(ws.Col), true
}
