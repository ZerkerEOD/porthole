package copilot

import (
	"os/exec"
	"strings"
)

// runShell runs a hook command line the way the CLI does, with nothing on
// standard input, and returns what it printed.
func runShell(cmd string) (string, error) {
	c := exec.Command("bash", "-c", cmd)
	c.Stdin = strings.NewReader("")
	out, err := c.Output()
	return string(out), err
}
