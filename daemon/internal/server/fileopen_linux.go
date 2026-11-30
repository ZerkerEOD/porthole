//go:build linux

package server

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// openResolved opens a regular file for reading by a path whose symbolic
// links have already been resolved. The kernel refuses the open when any
// element of the path is a link by then, so a directory swapped for a link
// after the path was checked cannot redirect the read.
func openResolved(path string) (*os.File, error) {
	how := unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &how)
	if err == nil {
		return os.NewFile(uintptr(fd), path), nil
	}
	// A kernel before 5.6, or a sandbox that filters the call: fall back
	// to refusing a link in the last element only.
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	}
	return nil, err
}
