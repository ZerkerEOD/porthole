//go:build linux

package proc

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// termiosOf reads the settings of the terminal a process has as its
// standard input. The file is reopened through the process's own entry for
// it, so it is that terminal also for a process that sees another /dev, and
// opening it never makes it this process's controlling terminal.
func termiosOf(pid int) (*unix.Termios, error) {
	fd, err := unix.Open("/proc/"+strconv.Itoa(pid)+"/fd/0", unix.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	return unix.IoctlGetTermios(fd, unix.TCGETS)
}
