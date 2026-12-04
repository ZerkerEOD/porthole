package proc

import (
	"os"
	"os/exec"
	"testing"
)

func TestDescendantsOfNoPid(t *testing.T) {
	procs := map[int]Process{1: {PID: 1, PPID: 0}, 2: {PID: 2, PPID: 1}, 3: {PID: 3, PPID: 2}}
	if d := Descendants(procs, 0); len(d) != 0 {
		t.Fatalf("descendants of 0: %+v", d)
	}
	if d := Descendants(procs, -1); len(d) != 0 {
		t.Fatalf("descendants of -1: %+v", d)
	}
	if d := Descendants(procs, 1); len(d) != 2 {
		t.Fatalf("descendants of 1: %+v", d)
	}
}

func TestIdentity(t *testing.T) {
	me := Identity(os.Getpid())
	if me == "" || me != Identity(os.Getpid()) {
		t.Fatalf("own identity %q", me)
	}
	if Identity(0) != "" || Identity(-5) != "" {
		t.Fatal("identity for no pid")
	}
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if Identity(pid) == "" {
		// It may already have ended; either way it must be gone after Wait.
		t.Log("child ended before it was looked at")
	}
	_ = cmd.Wait()
	if id := Identity(pid); id != "" {
		t.Fatalf("identity of an ended process: %q", id)
	}
}
