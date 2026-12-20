package proc

import (
	"os"
	"os/exec"
	"strings"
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

// Every process is in the table, so that parents can be followed through
// one of another user; such a process is marked.
func TestParsePSMarksAnotherUsersProcess(t *testing.T) {
	long := strings.Repeat("x", 200<<10)
	out := "    1     0     0 /sbin/init splash\n" +
		"  100     1  1000 /usr/bin/fish -l\n" +
		"  101   100  1000 /usr/bin/agent --prompt=" + long + "\n" +
		"  200     1  1001 /home/other/bin/agent -s ses_1\n" +
		"  bad line\n" +
		"  300     1  1000 tail -f a b\n"
	got := parsePS([]byte(out), 1000)
	if len(got) != 5 {
		t.Fatalf("%d processes", len(got))
	}
	for pid, foreign := range map[int]bool{1: true, 100: false, 101: false, 200: true, 300: false} {
		if got[pid].Foreign != foreign {
			t.Errorf("pid %d: foreign = %v", pid, got[pid].Foreign)
		}
	}
	if p := got[200]; p.PPID != 1 || p.Name != "agent" || p.Args != "/home/other/bin/agent -s ses_1" {
		t.Errorf("pid 200 = %+v", p)
	}
	// A line longer than a scanner's default does not end the table.
	if p := got[101]; p.Name != "agent" || len(p.Args) < len(long) {
		t.Errorf("the long line: name %q, %d bytes of args", p.Name, len(p.Args))
	}
	if got[300].Args != "tail -f a b" {
		t.Errorf("after the long line: %+v", got[300])
	}
}

func TestProcessesMarksNoneOfOurOwn(t *testing.T) {
	procs, err := Processes(t.Context())
	if err != nil {
		t.Skip(err)
	}
	if p, ok := procs[os.Getpid()]; !ok || p.Foreign {
		t.Fatalf("this process: %+v (found %v)", p, ok)
	}
}
