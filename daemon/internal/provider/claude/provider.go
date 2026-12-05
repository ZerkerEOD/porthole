package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/hooks"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Name is the provider id of Claude Code.
const Name = "claude"

// Provider is the Claude Code integration.
type Provider struct{}

var (
	_ provider.Provider        = Provider{}
	_ provider.HookInstaller   = Provider{}
	_ provider.ModelLister     = Provider{}
	_ provider.SettingSwitcher = Provider{}
	_ provider.HookDecoder     = Provider{}
	_ provider.LegacyHookRoute = Provider{}
	_ provider.SessionExtras   = Provider{}
)

func (Provider) Name() string              { return Name }
func (Provider) Label() string             { return "Claude" }
func (Provider) DefaultBinary() string     { return "claude" }
func (Provider) DefaultProfileDir() string { return DefaultProfileDir() }

func (Provider) Caps() provider.Caps {
	return provider.Caps{
		Hooks:     true,
		Approvals: true,
		Questions: true,
		// The order the app offers them in when starting a session.
		Modes:      []string{"default", "plan", "acceptEdits", "auto"},
		ModeSwitch: true,
		Queue:      true,
		Bang:       true,
		Subagents:  true,
		Images:     true,
		Efforts:    efforts,
		// /model and /effort, typed at the prompt; the CLI saves either as
		// the default for new sessions as well.
		ModelSwitch:    true,
		EffortSwitch:   true,
		SwitchPersists: true,
		PromptHook:     true,
		Screen:         true,
	}
}

// Match recognises the native binary and the npm install, which runs as
// "node /path/claude ..." (or under bun).
func (Provider) Match(p proc.Process) bool {
	if p.Name == "claude" {
		return true
	}
	f := strings.Fields(p.Args)
	return len(f) >= 2 && (p.Name == "node" || p.Name == "bun") && strings.HasSuffix(f[1], "/claude")
}

func (Provider) Profiles(extra []string, procs map[int]proc.Process) []provider.Profile {
	var out []provider.Profile
	for _, p := range Profiles(extra, procs) {
		out = append(out, provider.Profile{Dir: p.Dir, Store: p.Projects})
	}
	return out
}

// Live asks Claude Code for its running sessions under each profile. A
// Claude process that list does not name (older builds) is matched to the
// newest transcript in its working directory's project folder that was
// written since the process started.
func (Provider) Live(ctx context.Context, env provider.LiveEnv) []provider.Live {
	var out []provider.Live
	seen := map[string]bool{}
	claimed := map[int]bool{}
	for _, pp := range env.Profiles {
		prof := Profile{Dir: pp.Dir, Projects: pp.Store}
		agents, err := Agents(ctx, env.Binary, prof.Dir)
		if err != nil {
			if env.Debug != nil {
				env.Debug("claude agents --json", "profile", prof.Dir, "err", err)
			}
			continue
		}
		for _, a := range agents {
			if a.SessionID == "" {
				continue
			}
			l := provider.Live{SessionID: a.SessionID, Cwd: a.Cwd, ProfileDir: prof.Dir, Path: TranscriptPath(prof, a.Cwd, a.SessionID), PID: a.PID, Kind: a.Kind, Title: a.Name}
			if a.StartedAt > 0 {
				l.StartedAt = time.UnixMilli(a.StartedAt)
			}
			switch a.Status {
			case "busy":
				l.Status = transcript.StatusBusy
			case "idle":
				l.Status = transcript.StatusIdle
			case "waiting":
				l.Status = transcript.StatusWaitingInput
			default:
				l.Status = transcript.StatusUnknown
			}
			claimed[a.PID] = true
			seen[a.SessionID] = true
			out = append(out, l)
		}
	}
	for _, pr := range env.Procs {
		if claimed[pr.PID] {
			continue
		}
		cwd := pr.PaneCwd
		if cwd == "" {
			cwd = proc.Cwd(pr.PID)
		}
		started := proc.StartTime(pr.PID)
		for _, pp := range env.Profiles {
			dir := filepath.Join(pp.Store, EscapeCwd(cwd))
			m, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
			var best string
			var bestT time.Time
			for _, p := range m {
				st, err := os.Stat(p)
				if err != nil || st.ModTime().Before(started.Add(-5*time.Second)) {
					continue
				}
				if st.ModTime().After(bestT) {
					best, bestT = p, st.ModTime()
				}
			}
			if best == "" {
				continue
			}
			id := strings.TrimSuffix(filepath.Base(best), ".jsonl")
			if seen[id] {
				break
			}
			seen[id] = true
			out = append(out, provider.Live{SessionID: id, Cwd: cwd, ProfileDir: pp.Dir, Path: best, PID: pr.PID, Kind: "interactive", Status: transcript.StatusUnknown, StartedAt: started})
			break
		}
	}
	return out
}

func (Provider) List(p provider.Profile, minSize int64) ([]provider.Info, error) {
	infos, err := ListTranscripts(Profile{Dir: p.Dir, Projects: p.Store}, minSize)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Info, 0, len(infos))
	for _, in := range infos {
		out = append(out, neutral(in))
	}
	return out, nil
}

func (Provider) Summarize(path string) (*provider.Info, error) {
	in, err := Summarize(path)
	if err != nil {
		return nil, err
	}
	out := neutral(*in)
	return &out, nil
}

func neutral(in Info) provider.Info {
	return provider.Info{SessionID: in.SessionID, Path: in.Path, Cwd: in.Cwd, GitBranch: in.GitBranch, Title: in.Title, LastPrompt: in.LastPrompt, Model: in.Model, StartedAt: in.StartedAt, UpdatedAt: in.UpdatedAt, Size: in.Size, Sidechain: in.Sidechain}
}

func (Provider) NewParser() transcript.Parser { return NewParser() }

// efforts are the values of --effort.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// Models lists the aliases the CLI resolves to its latest models, then the
// full names recent sessions ran on. The CLI has no command that lists
// what an account can use, and it accepts any full model name.
func (Provider) Models(_ context.Context, env provider.ModelEnv) []provider.Model {
	out := []provider.Model{
		{ID: "fable", Label: "Fable (latest)"},
		{ID: "opus", Label: "Opus (latest)"},
		{ID: "sonnet", Label: "Sonnet (latest)"},
		{ID: "haiku", Label: "Haiku (latest)"},
	}
	return append(out, provider.SeenModels(env.Seen, 6, func(m string) bool { return strings.HasPrefix(m, "claude-") })...)
}

// SpawnArgv builds `claude [--resume id] [--permission-mode m] [--model m]
// [--effort e] [-- prompt]`. The prompt follows "--" so it is never read as a flag.
func (Provider) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	if req.Resume != "" {
		if !provider.SafeArg(req.Resume) {
			return nil, errors.New("bad resume id")
		}
		argv = append(argv, "--resume", req.Resume)
	}
	if req.PermissionMode != "" {
		if !provider.SafeArg(req.PermissionMode) {
			return nil, errors.New("bad permission mode")
		}
		argv = append(argv, "--permission-mode", req.PermissionMode)
	}
	if req.Model != "" {
		if !provider.SafeArg(req.Model) {
			return nil, errors.New("bad model")
		}
		argv = append(argv, "--model", req.Model)
	}
	if req.Effort != "" {
		if !provider.HasEffort(efforts, req.Effort) {
			return nil, errors.New("bad effort")
		}
		argv = append(argv, "--effort", req.Effort)
	}
	if req.Prompt != "" {
		argv = append(argv, "--", req.Prompt)
	}
	return argv, nil
}

func (Provider) Skills(profileDir, repo string) []provider.Skill { return Skills(profileDir, repo) }

// OwnsTranscript accepts a path inside the projects directory of a given
// profile, of ~/.claude, or of the daemon's own CLAUDE_CONFIG_DIR.
func (Provider) OwnsTranscript(profileDirs []string, path string) bool {
	dirs := append([]string(nil), profileDirs...)
	if h, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(h, ".claude"))
	}
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		dirs = append(dirs, v)
	}
	for _, d := range dirs {
		proj, err := filepath.EvalSymlinks(filepath.Join(d, "projects"))
		if err != nil {
			continue
		}
		if strings.HasPrefix(path, proj+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// ---- hooks ----

func (Provider) InstallHooks(profileDir, binary string, opt provider.HookOptions) (bool, string, error) {
	changed, err := hooks.InstallClaude(profileDir, binary, opt.PermissionTimeoutS)
	return changed, filepath.Join(profileDir, "settings.json"), err
}

func (Provider) UninstallHooks(profileDir string) (bool, error) {
	changed, err := hooks.UninstallClaude(profileDir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return changed, err
}

func (Provider) HooksInstalled(profileDir string) bool { return hooks.ClaudeInstalled(profileDir) }

// HookBinary implements provider.HookBinaryReporter.
func (Provider) HookBinary(profileDir string) string { return hooks.ClaudeBinary(profileDir) }

// ---- subagents, background tasks, usage ----

func (Provider) ListAgents(transcriptPath string) ([]transcript.AgentInfo, error) {
	return ListAgents(transcriptPath)
}

func (Provider) PendingTasks(transcriptPath string) ([]time.Time, error) {
	tasks, err := PendingTasks(transcriptPath)
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, t.LaunchedAt)
	}
	return out, nil
}

func (Provider) TranscriptUsage(transcriptPath string) (transcript.Usage, error) {
	return TranscriptUsage(transcriptPath)
}
