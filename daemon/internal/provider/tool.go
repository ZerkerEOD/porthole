package provider

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// ToolCommand prepares a helper program (a CLI asked one question) so that
// it cannot outlive ctx: the program runs in a process group of its own,
// and when ctx ends the whole group is killed, which also ends what a
// wrapper script started.
func ToolCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}
