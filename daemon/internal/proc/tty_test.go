package proc

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestHiddenLine(t *testing.T) {
	cases := []struct {
		name  string
		lflag uint64
		want  bool
	}{
		{"a shell waiting for a command", unix.ICANON | unix.ECHO | unix.ISIG, false},
		{"sudo, ssh, read -s: a line, not shown", unix.ICANON | unix.ISIG, true},
		{"a full-screen program or a line editor", unix.ISIG, false},
		{"raw with echo", unix.ECHO, false},
	}
	for _, c := range cases {
		if got := hiddenLine(c.lflag); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestHiddenInputWithoutATerminal(t *testing.T) {
	if _, err := HiddenInput(0); err == nil {
		t.Error("no process, and no error")
	}
	// A test's standard input is not a terminal.
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		t.Skip("run from a terminal")
	}
	if hidden, err := HiddenInput(os.Getpid()); err == nil || hidden {
		t.Errorf("a process with no terminal: hidden %v, err %v", hidden, err)
	}
}
