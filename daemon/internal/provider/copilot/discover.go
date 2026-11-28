package copilot

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
)

// Under a home directory (~/.copilot or $COPILOT_HOME) every session is a
// folder, session-state/<id>/, holding its event log, its metadata and,
// while a CLI has it open, a lock named after that CLI's process.
const (
	stateDir      = "session-state"
	eventsFile    = "events.jsonl"
	workspaceFile = "workspace.yaml"
)

// Profile is one home directory.
type Profile struct {
	Dir   string
	State string // real path of <dir>/session-state
}

// DefaultProfileDir is ~/.copilot unless COPILOT_HOME is set for the daemon.
func DefaultProfileDir() string {
	if v := os.Getenv("COPILOT_HOME"); v != "" {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".copilot")
}

// Profiles unions the default home, the COPILOT_HOME of running CLI
// processes and the extra directories.
func Profiles(extra []string, procs map[int]tmux.Process) []Profile {
	cands := append([]string{DefaultProfileDir()}, extra...)
	for pid, p := range procs {
		if !match(p) {
			continue
		}
		if v := tmux.Environ(pid)["COPILOT_HOME"]; v != "" {
			cands = append(cands, v)
		}
	}
	seen := map[string]bool{}
	var out []Profile
	for _, d := range cands {
		real, err := filepath.EvalSymlinks(filepath.Join(d, stateDir))
		if err != nil || seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, Profile{Dir: d, State: real})
	}
	return out
}

// match recognises the CLI. The npm install runs a small node launcher that
// starts the native binary, and both show the thread name "MainThread" as
// their process name, so the command line decides.
func match(p tmux.Process) bool {
	if p.Name == "copilot" {
		return true
	}
	f := strings.Fields(p.Args)
	if len(f) == 0 {
		return false
	}
	if filepath.Base(f[0]) == "copilot" {
		return true
	}
	return len(f) >= 2 && filepath.Base(f[0]) == "node" && strings.HasSuffix(f[1], "/copilot")
}

// EventsPath is where a session's event log is kept. The file appears with
// the session's first prompt.
func EventsPath(p Profile, id string) string { return filepath.Join(p.State, id, eventsFile) }

// sessionID reads the id from an event log path: <state>/<id>/events.jsonl.
func sessionID(path string) string { return filepath.Base(filepath.Dir(path)) }

// workspace is the part of workspace.yaml a session card shows.
type workspace struct {
	Cwd, Branch, Name    string
	CreatedAt, UpdatedAt time.Time
}

// readWorkspace reads a session's workspace.yaml, which is a flat list of
// "key: value" lines; only plain and quoted scalars are understood.
func readWorkspace(dir string) workspace {
	var w workspace
	f, err := os.Open(filepath.Join(dir, workspaceFile))
	if err != nil {
		return w
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.HasPrefix(k, " ") || strings.HasPrefix(k, "#") {
			continue
		}
		v = yamlScalar(strings.TrimSpace(v))
		switch k {
		case "cwd":
			w.Cwd = v
		case "branch":
			w.Branch = v
		case "name":
			w.Name = v
		case "created_at":
			w.CreatedAt = parseTime(v)
		case "updated_at":
			w.UpdatedAt = parseTime(v)
		}
	}
	return w
}

// yamlScalar unquotes a single-line YAML scalar.
func yamlScalar(v string) string {
	switch {
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		if s, err := strconv.Unquote(v); err == nil {
			return s
		}
		return v[1 : len(v)-1]
	}
	return v
}

// Info summarizes a session.
type Info struct {
	SessionID  string
	Path       string
	Cwd        string
	GitBranch  string
	Title      string
	LastPrompt string
	Model      string
	StartedAt  time.Time
	UpdatedAt  time.Time
	Size       int64
}

// Summarize reads a session's metadata file and the head and tail of its
// event log.
func Summarize(path string) (*Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	info := &Info{Path: path, Size: st.Size(), UpdatedAt: st.ModTime(), SessionID: sessionID(path)}
	first := ""
	scan := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var e event
			if json.Unmarshal(sc.Bytes(), &e) != nil {
				continue
			}
			// Only the small events are decoded; the log also holds the
			// system prompt and tool output.
			switch e.Type {
			case "session.start", "user.message", "assistant.message":
			default:
				continue
			}
			var d data
			if json.Unmarshal(e.Data, &d) != nil {
				continue
			}
			switch e.Type {
			case "session.start":
				if d.Context != nil {
					info.Cwd = d.Context.Cwd
				}
				info.StartedAt = parseTime(e.Timestamp)
			case "user.message":
				if prompt := firstLine(d.Content, 120); prompt != "" {
					if first == "" {
						first = prompt
					}
					info.LastPrompt = prompt
				}
			case "assistant.message":
				if d.Model != "" {
					info.Model = d.Model
				}
			}
		}
	}
	const head, tail = 256 * 1024, 256 * 1024
	scan(io.LimitReader(f, head))
	if st.Size() > head {
		start := st.Size() - tail
		if start < head {
			start = head
		}
		if _, err := f.Seek(start, io.SeekStart); err == nil {
			r := bufio.NewReader(f)
			_, _ = r.ReadBytes('\n')
			scan(r)
		}
	}
	// The metadata file follows the session: its directory after a /cwd and
	// its name after a /rename.
	w := readWorkspace(filepath.Dir(path))
	if w.Cwd != "" {
		info.Cwd = w.Cwd
	}
	info.GitBranch = w.Branch
	if info.StartedAt.IsZero() {
		info.StartedAt = w.CreatedAt
	}
	info.Title = firstNonEmpty(firstLine(w.Name, 120), first, info.LastPrompt, info.SessionID)
	return info, nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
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

// ListSessions returns the sessions under a profile that have an event log,
// newest first.
func ListSessions(p Profile, minSize int64) ([]Info, error) {
	ents, err := os.ReadDir(p.State)
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := EventsPath(p, e.Name())
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || st.Size() < minSize {
			continue
		}
		out = append(out, Info{Path: path, SessionID: e.Name(), Size: st.Size(), UpdatedAt: st.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// SessionForPID names the session a CLI process has open: the folder that
// holds a lock file named after the process, inuse.<pid>.lock.
func SessionForPID(p Profile, pid int) string {
	m, _ := filepath.Glob(filepath.Join(p.State, "*", "inuse."+strconv.Itoa(pid)+".lock"))
	if len(m) == 0 {
		return ""
	}
	return filepath.Base(filepath.Dir(m[0]))
}

// Builtin slash commands of the CLI, from `copilot help commands`.
var Builtin = []string{
	"add-dir", "agent", "allow-all", "ask", "autopilot", "changelog", "clear", "compact", "config", "context",
	"copy", "cwd", "delegate", "diff", "env", "exit", "experimental", "feedback", "fleet", "fork", "help", "ide",
	"init", "instructions", "limits", "list-dirs", "login", "logout", "lsp", "mcp", "memory", "model", "new",
	"permissions", "plan", "plugin", "pr", "remote", "rename", "research", "reset-allowed-tools", "restart",
	"resume", "review", "rewind", "sandbox", "search", "security-review", "session", "settings", "share",
	"skills", "statusline", "subagents", "tasks", "theme", "update", "usage", "user", "version", "worktree",
}

// Skills lists the skills of a home and a repository, then the commands
// that ship with the CLI. The CLI also reads a repository's Claude Code
// skills and commands.
func Skills(profileDir, repo string) []provider.Skill {
	var out []provider.Skill
	out = append(out, provider.SkillDirs(filepath.Join(profileDir, "skills"), "user", Name)...)
	if repo != "" {
		for _, d := range []string{filepath.Join(".github", "skills"), filepath.Join(".claude", "skills")} {
			out = append(out, provider.SkillDirs(filepath.Join(repo, d), "project", Name)...)
		}
		for _, c := range provider.CommandFiles(filepath.Join(repo, ".claude", "commands"), "project", Name) {
			c.Provider = Name
			out = append(out, c)
		}
	}
	for _, b := range Builtin {
		out = append(out, provider.Skill{Name: b, Source: "builtin", Provider: Name})
	}
	return provider.Dedupe(out)
}
