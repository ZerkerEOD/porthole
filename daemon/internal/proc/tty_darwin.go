//go:build darwin

package proc

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// termiosOf reads the settings of the terminal a process runs on, which ps
// names ("ttys003"). Opening it never makes it this process's controlling
// terminal.
func termiosOf(pid int) (*unix.Termios, error) {
	out, err := exec.Command("ps", "-o", "tty=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(string(out))
	if name == "" || name == "??" || strings.ContainsAny(name, "/. ") {
		return nil, errors.New("the process has no terminal")
	}
	fd, err := unix.Open("/dev/"+name, unix.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	return unix.IoctlGetTermios(fd, unix.TIOCGETA)
}
