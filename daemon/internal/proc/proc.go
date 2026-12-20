// Package proc reads the process table: which processes run, their parents,
// environment, open files and working directory.
package proc

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Process is one OS process as seen by ps.
type Process struct {
	PID  int
	PPID int
	Args string
	Name string // basename of argv[0]
	// Foreign says the process belongs to another user. Such a process is
	// in the table so that parents and children can be followed through
	// it, and is never taken for a session.
	Foreign bool
}

// Processes snapshots the process table: every process, each marked when it
// is not this user's.
func Processes(ctx context.Context) (map[int]Process, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,uid=,args=").Output()
	if err != nil {
		return nil, err
	}
	return parsePS(out, os.Getuid()), nil
}

// parsePS reads `ps -o pid=,ppid=,uid=,args=` output; self is the uid of
// the user the daemon runs as.
func parsePS(out []byte, self int) map[int]Process {
	procs := map[int]Process{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		uid, err3 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		args := strings.Join(f[3:], " ")
		procs[pid] = Process{PID: pid, PPID: ppid, Args: args, Name: filepath.Base(f[3]), Foreign: uid != self}
	}
	return procs
}

// Descendants returns every process below root (breadth-first), excluding
// root. A root of zero or less has no descendants: pid 1's parent is 0, so
// walking from 0 would return the whole process table.
func Descendants(procs map[int]Process, root int) []Process {
	if root <= 0 {
		return nil
	}
	children := map[int][]int{}
	for pid, p := range procs {
		children[p.PPID] = append(children[p.PPID], pid)
	}
	var out []Process
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if seen[ch] {
				continue
			}
			seen[ch] = true
			out = append(out, procs[ch])
			queue = append(queue, ch)
		}
	}
	return out
}

// Environ returns a process's environment (Linux: /proc; macOS: ps -E).
// Only the caller's own processes are readable, which is all we need.
func Environ(pid int) map[string]string {
	env := map[string]string{}
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		if err != nil {
			return env
		}
		for _, kv := range bytes.Split(b, []byte{0}) {
			if i := bytes.IndexByte(kv, '='); i > 0 {
				env[string(kv[:i])] = string(kv[i+1:])
			}
		}
		return env
	}
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("ps", "-E", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return env
		}
		for _, tok := range strings.Fields(string(out)) {
			if i := strings.IndexByte(tok, '='); i > 0 && strings.ToUpper(tok[:i]) == tok[:i] {
				env[tok[:i]] = tok[i+1:]
			}
		}
	}
	return env
}

// EnvValue returns one variable of a process's environment, "" when it is
// unset or the process cannot be read. Unlike Environ it keeps nothing else
// of the environment, which may hold keys.
func EnvValue(pid int, key string) string {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		if err != nil {
			return ""
		}
		prefix := []byte(key + "=")
		for len(b) > 0 {
			kv := b
			if i := bytes.IndexByte(b, 0); i >= 0 {
				kv, b = b[:i], b[i+1:]
			} else {
				b = nil
			}
			if bytes.HasPrefix(kv, prefix) {
				return string(kv[len(prefix):])
			}
		}
		return ""
	}
	return Environ(pid)[key]
}

// OpenFiles returns paths of regular files a process has open.
func OpenFiles(pid int) []string {
	var out []string
	if runtime.GOOS == "linux" {
		dir := "/proc/" + strconv.Itoa(pid) + "/fd"
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		for _, e := range ents {
			if p, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil && strings.HasPrefix(p, "/") {
				out = append(out, p)
			}
		}
		return out
	}
	if runtime.GOOS == "darwin" {
		b, err := exec.Command("lsof", "-p", strconv.Itoa(pid), "-Fn").Output()
		if err != nil {
			return nil
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "n/") {
				out = append(out, l[1:])
			}
		}
	}
	return out
}

// StartTime approximates when a process started using ps etimes.
func StartTime(pid int) time.Time {
	out, err := exec.Command("ps", "-o", "etimes=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return time.Time{}
	}
	secs, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return time.Time{}
	}
	return time.Now().Add(-time.Duration(secs) * time.Second)
}

// Cwd returns a process's working directory where the OS exposes it.
func Cwd(pid int) string {
	if runtime.GOOS == "linux" {
		if p, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd"); err == nil {
			return p
		}
	}
	return ""
}

// Identity returns a value that stays the same for as long as pid names the
// same process and differs once the number is reused: the start time as the
// system records it. It is empty when there is no such process.
func Identity(pid int) string {
	if pid <= 0 {
		return ""
	}
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return ""
		}
		// The command name sits in brackets and may hold spaces and
		// brackets itself; the fields are counted from its last ")".
		i := bytes.LastIndexByte(b, ')')
		if i < 0 {
			return ""
		}
		f := strings.Fields(string(b[i+1:]))
		// f[0] is the state (field 3); the start time is field 22. A zombie
		// is a process that has ended.
		if len(f) < 20 || f[0] == "Z" {
			return ""
		}
		return f[19]
	}
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
