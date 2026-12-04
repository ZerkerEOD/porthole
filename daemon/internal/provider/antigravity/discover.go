package antigravity

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// Where things live under a home directory (~/.gemini). The CLI keeps its
// own data in antigravity-cli; hooks and skills are shared with the other
// Antigravity products and sit beside it.
const (
	dataDir        = "antigravity-cli"
	hooksFile      = "config/hooks.json"
	transcriptFile = "transcript_full.jsonl" // typed tool arguments; transcript.jsonl is the model's copy
)

// Profile is one home directory.
type Profile struct {
	Dir   string
	Brain string // real path of <dir>/antigravity-cli/brain
}

// DefaultProfileDir is ~/.gemini. The CLI has no variable that moves it.
func DefaultProfileDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".gemini")
}

// Profiles returns the default home and the extra ones that hold CLI data.
func Profiles(extra []string) []Profile {
	seen := map[string]bool{}
	var out []Profile
	for _, d := range append([]string{DefaultProfileDir()}, extra...) {
		real, err := filepath.EvalSymlinks(filepath.Join(d, dataDir, "brain"))
		if err != nil || seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, Profile{Dir: d, Brain: real})
	}
	return out
}

// TranscriptPath is where a conversation's transcript is kept.
func TranscriptPath(p Profile, id string) string {
	return filepath.Join(p.Brain, id, ".system_generated", "logs", transcriptFile)
}

// conversationID reads the id from a transcript path:
// <brain>/<id>/.system_generated/logs/transcript_full.jsonl.
func conversationID(path string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// dataHome is the antigravity-cli directory a transcript belongs to.
func dataHome(path string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(path)))))
}

// Info summarizes a transcript.
type Info struct {
	SessionID   string
	Path        string
	Cwd         string
	GitBranch   string
	Title       string
	FirstPrompt string
	LastPrompt  string
	Model       string
	StartedAt   time.Time
	UpdatedAt   time.Time
	Size        int64
}

// Summarize reads the head and the tail of a transcript. The transcript does
// not say where the conversation ran; that comes from the CLI's own index.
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
	info := &Info{Path: path, Size: st.Size(), UpdatedAt: st.ModTime(), SessionID: conversationID(path)}
	scan := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var s step
			if json.Unmarshal(sc.Bytes(), &s) != nil || s.Index == nil {
				continue
			}
			switch s.Type {
			case stepUser:
				prompt := firstLine(userRequest(s.Content), 120)
				if prompt == "" {
					continue
				}
				if info.FirstPrompt == "" && *s.Index == 0 {
					info.FirstPrompt = prompt
				}
				info.LastPrompt = prompt
			case stepPlanner:
				if s.Model != "" {
					info.Model = s.Model
				}
			}
			if t := parseTime(s.CreatedAt); !t.IsZero() && info.StartedAt.IsZero() && *s.Index == 0 {
				info.StartedAt = t
			}
		}
	}
	const head, tail = 128 * 1024, 128 * 1024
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
	ws := workspaceOf(dataHome(path), info.SessionID)
	info.Cwd, info.GitBranch = ws.Cwd, ws.Branch
	info.Title = firstNonEmpty(ws.Title, info.FirstPrompt, info.LastPrompt, info.SessionID)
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

// ListTranscripts returns the transcripts under a profile, newest first.
func ListTranscripts(p Profile, minSize int64) ([]Info, error) {
	ents, err := os.ReadDir(p.Brain)
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		path := TranscriptPath(p, e.Name())
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || st.Size() < minSize {
			continue
		}
		out = append(out, Info{Path: path, SessionID: e.Name(), Size: st.Size(), UpdatedAt: st.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// conversationOf names the conversation a running process has open. The CLI
// holds <home>/antigravity-cli/presence/<id>.lock for as long as it works on
// a conversation; a CLI that has not been given a prompt yet holds none.
func conversationOf(p Profile, files []string) string {
	presence := filepath.Join(filepath.Dir(p.Brain), "presence") + string(filepath.Separator)
	for _, f := range files {
		if strings.HasPrefix(f, presence) && strings.HasSuffix(f, ".lock") {
			if id := strings.TrimSuffix(f[len(presence):], ".lock"); id != "" && !strings.ContainsRune(id, filepath.Separator) {
				return id
			}
		}
	}
	return ""
}

// ConversationForPID is conversationOf over a process's open files.
func ConversationForPID(p Profile, pid int) string {
	return conversationOf(p, proc.OpenFiles(pid))
}

// Builtin slash commands of the CLI, from its reference
// (antigravity.google/docs/cli/reference).
var Builtin = []string{
	"add-dir", "agents", "artifact", "boost", "browser", "btw", "changelog", "clear", "codesearch", "compact",
	"config", "context", "copy", "credits", "diff", "effort", "exit", "feedback", "fork", "goal", "grill-me",
	"help", "hooks", "keybindings", "learn", "logout", "mcp", "model", "open", "permissions", "plan", "plugin",
	"rename", "remote-control", "resume", "rewind", "schedule", "skills", "statusline", "swarm", "tasks",
	"teamwork", "title", "usage", "voice",
}

// Skills lists the skills of a home and a repository, then the skills and
// commands that ship with the CLI.
func Skills(profileDir, repo string) []provider.Skill {
	var out []provider.Skill
	for _, d := range []string{filepath.Join("config", "skills"), filepath.Join(dataDir, "skills"), "skills"} {
		out = append(out, provider.SkillDirs(filepath.Join(profileDir, d), "user", Name)...)
	}
	if repo != "" {
		out = append(out, provider.SkillDirs(filepath.Join(repo, ".agents", "skills"), "project", Name)...)
	}
	out = append(out, provider.SkillDirs(filepath.Join(profileDir, dataDir, "builtin", "skills"), "builtin", Name)...)
	for _, b := range Builtin {
		out = append(out, provider.Skill{Name: b, Source: "builtin", Provider: Name})
	}
	return provider.Dedupe(out)
}
