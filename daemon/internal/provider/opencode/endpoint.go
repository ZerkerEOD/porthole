package opencode

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// endpoint is where the server of a terminal interface listens and what it
// asks for. The password is the one the CLI made for that server: read from
// the server process or from the CLI's own state file, kept in memory for
// as long as that process lives, and written nowhere.
type endpoint struct {
	pid   int
	ident string // proc.Identity of pid when this was read
	port  int
	pass  string
}

var (
	epMu sync.Mutex
	// servers maps a terminal interface to the process that serves it, as
	// the last scan found them.
	servers = map[int]int{}
	// endpoints is keyed by server process.
	endpoints = map[int]*endpoint{}
)

// shown maps a terminal interface to the session it shows: as the last scan
// worked it out, or as the daemon set it up when it started the interface.
var shown = map[int]string{}

// where maps a terminal interface to the folder its session is in, or its
// own folder while it shows none.
var where = map[int]string{}

func noteWhere(tui int, dir string) {
	epMu.Lock()
	if dir == "" {
		delete(where, tui)
	} else {
		where[tui] = dir
	}
	epMu.Unlock()
}

// windowDir is the folder a terminal interface runs in.
func windowDir(tui int) string {
	if tui <= 0 {
		return ""
	}
	return proc.Cwd(tui)
}

// pinned maps a terminal interface to the session the daemon made for it
// when it started it. The window opens that session a moment later; until
// it has shown a session, its being on "New session" says nothing.
var pinned = map[int]string{}

func pin(tui int, session string) {
	epMu.Lock()
	pinned[tui] = session
	epMu.Unlock()
}

func dropPin(tui int) {
	epMu.Lock()
	delete(pinned, tui)
	epMu.Unlock()
}

func pinnedTo(tui int) string {
	epMu.Lock()
	defer epMu.Unlock()
	return pinned[tui]
}

// fresh holds the terminal interfaces whose window was last read on a
// session that does not exist yet. A window that cannot be read for a
// while (another view covers its tabs) is still where it was.
var fresh = map[int]bool{}

func noteFresh(tui int, is bool) {
	epMu.Lock()
	if is {
		fresh[tui] = true
	} else {
		delete(fresh, tui)
	}
	epMu.Unlock()
}

func wasFresh(tui int) bool {
	epMu.Lock()
	defer epMu.Unlock()
	return fresh[tui]
}

func noteShown(tui int, session string) {
	epMu.Lock()
	shown[tui] = session
	epMu.Unlock()
}

func forgetShown(tui int) {
	epMu.Lock()
	delete(shown, tui)
	epMu.Unlock()
}

func shownBy(tui int) string {
	epMu.Lock()
	defer epMu.Unlock()
	return shown[tui]
}

// noteServer records which process serves a terminal interface.
func noteServer(tui, srv int) {
	epMu.Lock()
	servers[tui] = srv
	epMu.Unlock()
}

// forgetServers drops what is known of interfaces that are gone, and the
// lists kept of servers that serve none any more.
func forgetServers(alive map[int]bool) {
	used := map[int]bool{}
	defer func() { forgetListsExcept(used) }()
	epMu.Lock()
	defer epMu.Unlock()
	for tui, srv := range servers {
		if !alive[tui] {
			delete(servers, tui)
			continue
		}
		used[srv] = true
	}
	for tui := range shown {
		if !alive[tui] {
			delete(shown, tui)
		}
	}
	for tui := range pinned {
		if !alive[tui] {
			delete(pinned, tui)
		}
	}
	for tui := range fresh {
		if !alive[tui] {
			delete(fresh, tui)
		}
	}
	for tui := range where {
		if !alive[tui] {
			delete(where, tui)
		}
	}
	for srv := range endpoints {
		if !used[srv] {
			delete(endpoints, srv)
		}
	}
}

// knownPlaces lists the folders the interfaces running now have a session
// in (or run in, with none), each with the server that serves it.
func knownPlaces() []place {
	epMu.Lock()
	defer epMu.Unlock()
	seen := map[place]bool{}
	var out []place
	for tui, srv := range servers {
		at := place{srv, where[tui]}
		if srv > 0 && at.dir != "" && !seen[at] {
			seen[at] = true
			out = append(out, at)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].pid != out[j].pid {
			return out[i].pid < out[j].pid
		}
		return out[i].dir < out[j].dir
	})
	return out
}

func unreachable(why string) error {
	return fmt.Errorf("%w: %s", provider.ErrUnreachable, why)
}

// endpointOf returns the endpoint of the server that serves a terminal
// interface.
func endpointOf(tui int) (*endpoint, error) {
	epMu.Lock()
	srv := servers[tui]
	epMu.Unlock()
	return endpointOfServer(srv)
}

func endpointOfServer(srv int) (*endpoint, error) {
	if srv <= 0 {
		return nil, unreachable("no server process is known for the session")
	}
	ident := proc.Identity(srv)
	if ident == "" {
		dropEndpoint(srv)
		return nil, unreachable("the server process is gone")
	}
	epMu.Lock()
	ep := endpoints[srv]
	epMu.Unlock()
	if ep != nil && ep.ident == ident {
		return ep, nil
	}
	port := listenPort(srv)
	if port == 0 {
		return nil, unreachable("the server process listens on no local port")
	}
	pass := proc.EnvValue(srv, "OPENCODE_PASSWORD")
	if pass == "" {
		pass = servicePassword(srv)
	}
	if pass == "" {
		return nil, unreachable("the server's password could not be read")
	}
	ep = &endpoint{pid: srv, ident: ident, port: port, pass: pass}
	epMu.Lock()
	endpoints[srv] = ep
	epMu.Unlock()
	return ep, nil
}

func dropEndpoint(srv int) {
	epMu.Lock()
	delete(endpoints, srv)
	epMu.Unlock()
}

// servicePassword is the password of the background service, from the
// state file that names its process: only when that process is srv.
func servicePassword(srv int) string {
	b, err := os.ReadFile(filepath.Join(stateDir(), "service.json"))
	if err != nil {
		return ""
	}
	var s struct {
		PID      int    `json:"pid"`
		Password string `json:"password"`
	}
	if json.Unmarshal(b, &s) != nil || s.PID != srv {
		return ""
	}
	return s.Password
}

// listenPort returns the port on 127.0.0.1 that process pid itself listens
// on: a listening socket that is one of the process's own, so that nothing
// else on the machine can stand in for the server. 0 when there is none,
// which includes a process in a network of its own.
func listenPort(pid int) int {
	if runtime.GOOS == "linux" {
		return listenPortProc(pid, "/proc")
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-iTCP", "-sTCP:LISTEN", "-P", "-n", "-Fn").Output()
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(out), "\n") {
		if host, port, ok := strings.Cut(strings.TrimPrefix(l, "n"), ":"); ok && strings.HasPrefix(l, "n") && host == "127.0.0.1" {
			if n, err := strconv.Atoi(port); err == nil && n > 0 && n < 65536 {
				return n
			}
		}
	}
	return 0
}

// listenPortProc reads the sockets of pid and the table of listening
// sockets from a proc file system.
func listenPortProc(pid int, root string) int {
	dir := filepath.Join(root, strconv.Itoa(pid), "fd")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	inodes := map[string]bool{}
	for _, e := range ents {
		l, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if ino, ok := strings.CutPrefix(l, "socket:["); ok {
			inodes[strings.TrimSuffix(ino, "]")] = true
		}
	}
	if len(inodes) == 0 {
		return 0
	}
	f, err := os.Open(filepath.Join(root, "net", "tcp"))
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode ...
		fl := strings.Fields(sc.Text())
		if len(fl) < 10 || fl[3] != "0A" || !inodes[fl[9]] {
			continue
		}
		addr, port, ok := strings.Cut(fl[1], ":")
		if !ok || addr != "0100007F" {
			continue
		}
		if n, err := strconv.ParseInt(port, 16, 32); err == nil && n > 0 {
			return int(n)
		}
	}
	return 0
}
