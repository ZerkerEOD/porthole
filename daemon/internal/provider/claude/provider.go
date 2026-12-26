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

// Provider is the Claude Code integration. The zero value is Claude Code
// itself; with agent set it is one of the owner's agents built on it, which
// is the same CLI run from another home under another name.
type Provider struct {
	agent *provider.InstanceSpec
	// fam is set on Claude Code itself while the owner has agents built on
	// it: the homes it leaves to them.
	fam *family
}

var (
	_ provider.Instancer       = Provider{}
	_ provider.Based           = Provider{}
	_ provider.Provider        = Provider{}
	_ provider.HookInstaller   = Provider{}
	_ provider.ModelLister     = Provider{}
	_ provider.SettingSwitcher = Provider{}
	_ provider.HookDecoder     = Provider{}
	_ provider.LegacyHookRoute = Provider{}
	_ provider.SessionExtras   = Provider{}
)

func (p Provider) Name() string {
	if p.agent != nil {
		return p.agent.ID
	}
	return Name
}

func (p Provider) Label() string {
	if p.agent != nil {
		if p.agent.Label != "" {
			return p.agent.Label
		}
		return p.agent.ID
	}
	return "Claude"
}

func (Provider) DefaultBinary() string { return "claude" }

func (p Provider) DefaultProfileDir() string {
	if p.agent != nil {
		return p.agent.Home
	}
	return DefaultProfileDir()
}

func (p Provider) Caps() provider.Caps {
	return provider.Caps{
		Hooks:     true,
		Approvals: true,
		Questions: true,
		// The order the app offers them in when starting a session; the
		// first is the one a session starts in when asked for none.
		Modes:      p.modes(),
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
// "node /path/claude ..." (or under bun). While the owner has agents built
// on Claude Code, a process is the one's whose home it runs from.
func (p Provider) Match(pr proc.Process) bool {
	if !isCLI(pr) {
		return false
	}
	return !p.split() || p.owns(storeOf(homeOf(pr.PID)))
}

func isCLI(p proc.Process) bool {
	if p.Name == "claude" {
		return true
	}
	f := strings.Fields(p.Args)
	return len(f) >= 2 && (p.Name == "node" || p.Name == "bun") && strings.HasSuffix(f[1], "/claude")
}

// Profiles are the homes this provider watches. An agent has the one it was
// given, whether or not anything runs there or it exists yet; Claude Code
// has the rest.
func (p Provider) Profiles(extra []string, procs map[int]proc.Process) []provider.Profile {
	if p.agent != nil {
		return []provider.Profile{{Dir: p.agent.Home, Store: storeOf(p.agent.Home)}}
	}
	var out []provider.Profile
	for _, pr := range Profiles(extra, procs) {
		if p.fam.taken(pr.Projects) {
			continue
		}
		out = append(out, provider.Profile{Dir: pr.Dir, Store: pr.Projects})
	}
	return out
}

// Live asks Claude Code for its running sessions under each profile. A
// Claude process that list does not name (older builds) is matched to the
// newest transcript in its working directory's project folder that was
// written since the process started.
func (p Provider) Live(ctx context.Context, env provider.LiveEnv) []provider.Live {
	if p.agent != nil && len(env.Procs) == 0 {
		// Nothing of this agent runs: do not start the CLI to be told so,
		// which would also create a home that is not there yet.
		return nil
	}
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
			if p.split() && a.PID > 0 && !p.owns(storeOf(homeOf(a.PID))) {
				// A session of another home, should the CLI list one.
				continue
			}
			l := provider.Live{SessionID: a.SessionID, Cwd: a.Cwd, ProfileDir: prof.Dir, Path: TranscriptPath(prof, a.Cwd, a.SessionID), PID: a.PID, Kind: a.Kind, Title: a.Name}
			if a.StartedAt > 0 {
				l.StartedAt = time.UnixMilli(a.StartedAt)
			}
			l.Detail = "claude says " + a.Status
			switch a.Status {
			case "busy":
				l.Status = transcript.StatusBusy
				// The list says busy for a turn that is over while a
				// background shell command is still alive. The session's own
				// file tells the two apart.
				if sessionFileStatus(prof.Dir, a.PID, a.SessionID) == statusShell {
					l.Status, l.Shells = transcript.StatusIdle, true
					l.Detail += ", session file says " + statusShell
				}
			case statusShell:
				l.Status, l.Shells = transcript.StatusIdle, true
			case "idle":
				l.Status = transcript.StatusIdle
			case "waiting":
				// The list says what a session waits for. An approval is
				// not a question: taken for one, the status went back and
				// forth with the hook's on every scan.
				l.Status = waitingStatus(a.WaitingFor)
			default:
				l.Status = transcript.StatusUnknown
			}
			if a.WaitingFor != "" {
				l.Detail += " (" + a.WaitingFor + ")"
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
			out = append(out, provider.Live{SessionID: id, Cwd: cwd, ProfileDir: pp.Dir, Path: best, PID: pr.PID, Kind: "interactive", Status: transcript.StatusUnknown, Detail: "not in claude's session list", StartedAt: started})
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
func (p Provider) Models(_ context.Context, env provider.ModelEnv) []provider.Model {
	if p.agent != nil {
		// An agent talks to a server of the owner's: Anthropic's aliases
		// mean nothing there. What its sessions ran on is all that is known,
		// unless the configuration lists the models.
		return provider.SeenModels(env.Seen, 6, nil)
	}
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
//
// An agent is started by its launcher, with the same flags after it; one
// without a launcher by the binary with the home set. The launcher comes
// from the owner's configuration alone: nothing in a request is put before
// it or changes it.
func (p Provider) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	if p.agent != nil {
		if len(p.agent.Launch) > 0 {
			argv = append([]string(nil), p.agent.Launch...)
		} else {
			argv = []string{"env", homeEnv + "=" + p.agent.Home, binary}
		}
	}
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

func (p Provider) Skills(profileDir, repo string) []provider.Skill {
	out := Skills(profileDir, repo)
	if p.agent != nil {
		for i := range out {
			out[i].Provider = p.agent.ID
		}
	}
	return out
}

// OwnsTranscript accepts a path inside the projects directory of a given
// profile, of ~/.claude, or of the daemon's own CLAUDE_CONFIG_DIR. An agent
// accepts what is in its own home's and nothing else, and Claude Code
// leaves those alone whatever profile is named.
func (p Provider) OwnsTranscript(profileDirs []string, path string) bool {
	if p.agent != nil {
		return inside(storeOf(p.agent.Home), path)
	}
	if p.fam != nil {
		for _, h := range p.fam.homes {
			if inside(storeOf(h), path) {
				return false
			}
		}
	}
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

func (Provider) PendingTasks(transcriptPath string) ([]provider.PendingTask, error) {
	tasks, err := PendingTasks(transcriptPath)
	if err != nil {
		return nil, err
	}
	out := make([]provider.PendingTask, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, provider.PendingTask{LaunchedAt: t.LaunchedAt, Shell: t.Shell})
	}
	return out, nil
}

func (Provider) TranscriptUsage(transcriptPath string) (transcript.Usage, error) {
	return TranscriptUsage(transcriptPath)
}

// waitingPermission is what `claude agents --json` gives as waitingFor while
// a permission dialog is open.
const waitingPermission = "permission prompt"

// waitingStatus maps what a waiting session waits for to its status.
func waitingStatus(waitingFor string) string {
	if strings.EqualFold(strings.TrimSpace(waitingFor), waitingPermission) {
		return transcript.StatusWaitingPermission
	}
	return transcript.StatusWaitingInput
}
