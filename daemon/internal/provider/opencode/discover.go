package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// Name is the provider id of OpenCode.
const Name = "opencode"

// Profile is one data folder of the CLI: Dir as it was named, Store its
// real path, which holds the database.
type Profile struct {
	Dir   string
	Store string
}

func (p Profile) db() string { return filepath.Join(p.Store, dbFile) }

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// DefaultProfileDir is where the CLI keeps its data: opencode under
// XDG_DATA_HOME, or under ~/.local/share.
func DefaultProfileDir() string {
	if x := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "opencode")
	}
	return filepath.Join(homeDir(), ".local", "share", "opencode")
}

// stateDir is where the CLI of the default data folder keeps its state,
// among it the address of its background service.
func stateDir() string {
	if x := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "opencode")
	}
	return filepath.Join(homeDir(), ".local", "state", "opencode")
}

// Profiles returns the default data folder and the extra ones that hold a
// database, each once. A wrapper that runs the CLI in a sandbox gives it a
// folder of its own, which the environment of the process does not name: it
// has to be listed in the configuration.
func Profiles(extra []string) []Profile {
	seen := map[string]bool{}
	var out []Profile
	for _, d := range append([]string{DefaultProfileDir()}, extra...) {
		if d == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(d)
		if err != nil || seen[real] {
			continue
		}
		if st, err := os.Stat(filepath.Join(real, dbFile)); err != nil || !st.Mode().IsRegular() {
			continue
		}
		seen[real] = true
		out = append(out, Profile{Dir: d, Store: real})
	}
	return out
}

// Words of the command line that are not the terminal interface: with one
// of them first, the process is a server, a one-shot run or a tool.
var subcommands = map[string]bool{
	"upgrade": true, "uninstall": true, "acp": true, "api": true, "debug": true, "auth": true, "mcp": true,
	"plugin": true, "models": true, "stats": true, "mini": true, "run": true, "session": true, "service": true,
	"reload": true, "machine": true, "pair": true, "serve": true, "completion": true, "help": true,
}

// Flags of the terminal interface that take a value.
var valueFlags = map[string]bool{"-s": true, "--session": true, "--server": true, "--log-level": true}

// tuiArgs reads the command line of an opencode process. tui is true when
// it is the terminal interface; session is the id it was told to open, and
// standalone whether it runs a server of its own.
func tuiArgs(args string) (tui bool, session string, standalone bool, server string) {
	f := strings.Fields(args)
	if len(f) == 0 {
		return false, "", false, ""
	}
	for i := 1; i < len(f); i++ {
		a := f[i]
		switch {
		case a == "-p" || a == "--prompt" || strings.HasPrefix(a, "--prompt="):
			// The rest is the prompt, which may hold any word.
			return true, session, standalone, server
		case a == "--standalone":
			standalone = true
		case a == "-h" || a == "--help" || a == "-v" || a == "--version":
			return false, "", false, ""
		case strings.HasPrefix(a, "--session="):
			session = strings.TrimPrefix(a, "--session=")
		case strings.HasPrefix(a, "--server="):
			server = strings.TrimPrefix(a, "--server=")
		case valueFlags[a]:
			if i+1 < len(f) {
				switch a {
				case "-s", "--session":
					session = f[i+1]
				case "--server":
					server = f[i+1]
				}
				i++
			}
		case strings.HasPrefix(a, "-"):
			// A flag without a value.
		default:
			if subcommands[a] {
				return false, "", false, ""
			}
			// Anything else in first place is not a mode this version
			// names; the terminal interface is what a bare word starts.
			return true, session, standalone, server
		}
	}
	if !sessionID.MatchString(session) {
		session = ""
	}
	return true, session, standalone, server
}

func match(p proc.Process) bool {
	if p.Name != Name {
		return false
	}
	tui, _, _, _ := tuiArgs(p.Args)
	return tui
}

// serverOf returns the process that serves a terminal interface: the
// server it started for itself, or the background service of the default
// data folder. 0 when neither is found, or when it talks to a server
// somewhere else.
func serverOf(pid int, table map[int]proc.Process) int {
	for cpid, c := range table {
		if c.PPID == pid && c.Name == Name && !c.Foreign && isServe(c.Args) {
			return cpid
		}
	}
	p, ok := table[pid]
	if !ok {
		return 0
	}
	if _, _, standalone, server := tuiArgs(p.Args); standalone || server != "" {
		return 0
	}
	return servicePID(table)
}

func isServe(args string) bool {
	f := strings.Fields(args)
	return len(f) > 1 && f[1] == "serve"
}

// servicePID is the background service, as the state file names it and the
// process table confirms.
func servicePID(table map[int]proc.Process) int {
	b, err := os.ReadFile(filepath.Join(stateDir(), "service.json"))
	if err != nil {
		return 0
	}
	// Only the pid is read here. The file also holds the service's
	// password, which this function has no use for.
	var s struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(b, &s) != nil || s.PID <= 0 {
		return 0
	}
	if p, ok := table[s.PID]; !ok || p.Foreign || p.Name != Name || !isServe(p.Args) {
		return 0
	}
	return s.PID
}

// profileOf finds the data folder a server process works in: the profile
// whose database is the very file the process has open. The process may run
// in a sandbox where that file has another path, so files are compared, not
// names.
func profileOf(pid int, profiles []Profile) (Profile, bool) {
	if pid <= 0 || len(profiles) == 0 {
		return Profile{}, false
	}
	if runtime.GOOS == "linux" {
		dir := "/proc/" + strconv.Itoa(pid) + "/fd"
		ents, err := os.ReadDir(dir)
		if err != nil {
			return Profile{}, false
		}
		for _, e := range ents {
			fd := filepath.Join(dir, e.Name())
			if l, err := os.Readlink(fd); err != nil || filepath.Base(l) != dbFile {
				continue
			}
			open, err := os.Stat(fd)
			if err != nil {
				continue
			}
			for _, p := range profiles {
				if st, err := os.Stat(p.db()); err == nil && os.SameFile(st, open) {
					return p, true
				}
			}
		}
		return Profile{}, false
	}
	for _, f := range proc.OpenFiles(pid) {
		if filepath.Base(f) != dbFile {
			continue
		}
		real, err := filepath.EvalSymlinks(f)
		if err != nil {
			continue
		}
		for _, p := range profiles {
			if p.db() == real {
				return p, true
			}
		}
	}
	return Profile{}, false
}

// Built-in slash commands of the terminal interface that make sense to
// type from a phone.
var builtin = []string{"init", "review", "goal", "models", "agents", "variants", "sessions", "compact", "new", "clear"}

// Skills lists the slash commands a session can be given: the skills under
// the folders the CLI reads, and its own commands.
func Skills(repo string) []provider.Skill {
	var out []provider.Skill
	h := homeDir()
	for _, d := range []string{filepath.Join(h, ".config", "opencode", "skills"), filepath.Join(h, ".claude", "skills"), filepath.Join(h, ".agents", "skills")} {
		out = append(out, provider.SkillDirs(d, "user", Name)...)
	}
	if repo != "" {
		for _, d := range []string{filepath.Join(".opencode", "skills"), filepath.Join(".claude", "skills"), filepath.Join(".agents", "skills")} {
			out = append(out, provider.SkillDirs(filepath.Join(repo, d), "project", Name)...)
		}
	}
	for _, b := range builtin {
		out = append(out, provider.Skill{Name: b, Source: "builtin", Provider: Name})
	}
	return provider.Dedupe(out)
}

func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}
