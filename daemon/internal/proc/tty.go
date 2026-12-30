package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

// HiddenInput reports whether the terminal a process runs on is reading a
// line it does not show: the settings sudo, ssh, getpass and a shell's
// "read -s" leave it in while they wait for a password. That is a terminal
// that still takes whole lines (ICANON) and has stopped echoing them (ECHO
// off).
//
// A full-screen program or a line editor has echo off as well, but takes
// its input a key at a time and draws what was typed itself: what is typed
// there is shown, so it does not count.
func HiddenInput(pid int) (bool, error) {
	if pid <= 0 {
		return false, errors.New("no process")
	}
	t, err := termiosOf(pid)
	if err != nil {
		return false, err
	}
	return hiddenLine(uint64(t.Lflag)), nil
}

// hiddenLine tells a terminal's local flags that read a hidden line.
func hiddenLine(lflag uint64) bool {
	return lflag&unix.ICANON != 0 && lflag&unix.ECHO == 0
}
