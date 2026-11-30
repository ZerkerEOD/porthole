//go:build !linux

package server

import (
	"os"
	"syscall"
)

// openResolved opens a regular file for reading by a path whose symbolic
// links have already been resolved, refusing one whose last element has
// become a link since.
func openResolved(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
