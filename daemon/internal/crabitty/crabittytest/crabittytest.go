// Package crabittytest gives tests a Crabitty session service of their own,
// so they never touch the sessions of the person running them.
package crabittytest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty"
)

// New returns a client bound to a session service whose socket, state and
// configuration live in a folder made for the test. The service starts
// with the first session and is stopped, and the folder removed, when the
// test ends. env is added to the environment of the service and of every
// program it runs. The test is skipped when Crabitty is not installed or
// is older than the backend needs.
func New(t testing.TB, env ...string) *crabitty.Client {
	t.Helper()
	if _, err := exec.LookPath("crabitty"); err != nil {
		t.Skip("crabitty not installed")
	}
	// The socket's folder must be the user's own and closed to others, and
	// a socket path is short: a folder straight under the temp directory.
	dir, err := os.MkdirTemp("", "phcb")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"run", "state", "config"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := &crabitty.Client{Binary: "crabitty", Env: append([]string{
		"CRABITTY_SESSIOND_SOCKET=" + filepath.Join(dir, "run", "s.sock"),
		"XDG_STATE_HOME=" + filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
	}, env...)}
	if !c.Available(context.Background()) {
		_ = os.RemoveAll(dir)
		t.Skip("crabitty is older than this backend needs: " + c.Why(context.Background()))
	}
	run := func(args ...string) int {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "crabitty", args...)
		cmd.Env = append(os.Environ(), c.Env...)
		if err := cmd.Run(); err != nil {
			if xe, ok := err.(*exec.ExitError); ok {
				return xe.ExitCode()
			}
			return -1
		}
		return 0
	}
	t.Cleanup(func() {
		run("kill-server", "-y")
		// The service writes its last records as it stops: the folder goes
		// once the service says it is not running (status 4) and nothing is
		// added to the folder any more.
		for i := 0; i < 40; i++ {
			if run("sessiond", "--status") == 4 && os.RemoveAll(dir) == nil {
				time.Sleep(150 * time.Millisecond)
				if _, err := os.Stat(dir); os.IsNotExist(err) {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		_ = os.RemoveAll(dir)
	})
	return c
}
