package antigravity

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Name is the provider id of Antigravity CLI.
const Name = "antigravity"

// Provider is the Antigravity CLI integration.
type Provider struct{}

var (
	_ provider.Provider      = Provider{}
	_ provider.HookInstaller = Provider{}
	_ provider.HookDecoder   = Provider{}
	_ provider.ScreenReader  = Provider{}
	_ provider.AccountReader = Provider{}
	_ provider.UsageReader   = Provider{}
)

func (Provider) Name() string              { return Name }
func (Provider) Label() string             { return "Antigravity" }
func (Provider) DefaultBinary() string     { return "agy" }
func (Provider) DefaultProfileDir() string { return DefaultProfileDir() }

// Modes a session can be started in, in the order the app offers them. The
// first is the CLI's own default and takes no flag.
const (
	modeDefault     = "default"
	modeAcceptEdits = "accept-edits"
	modePlan        = "plan"
	modeAuto        = "auto"
)

// Caps: hooks report the start and the end of a turn, and the transcript
// says the same for a home without hooks. No hook reports a prompt that
// waits for an answer or the mode of a running session; both are read off
// the terminal screen (screen.go), so they exist for sessions in tmux only.
func (Provider) Caps() provider.Caps {
	return provider.Caps{
		Hooks:            true,
		Approvals:        true,
		Modes:            []string{modeDefault, modeAcceptEdits, modePlan, modeAuto},
		Efforts:          efforts,
		ModeSwitch:       true,
		PromptHook:       true,
		TranscriptStatus: true,
		Screen:           true,
	}
}

// Match recognises the CLI by its process name; it is a native binary.
func (Provider) Match(p proc.Process) bool { return p.Name == "agy" }

func (Provider) Profiles(extra []string, _ map[int]proc.Process) []provider.Profile {
	var out []provider.Profile
	for _, p := range Profiles(extra) {
		out = append(out, provider.Profile{Dir: p.Dir, Store: p.Brain})
	}
	return out
}

// Live maps each CLI process to the conversation it holds open. A CLI that
// is waiting for its first prompt has no conversation yet and is not listed.
func (Provider) Live(_ context.Context, env provider.LiveEnv) []provider.Live {
	var out []provider.Live
	seen := map[string]bool{}
	for _, pr := range env.Procs {
		files := proc.OpenFiles(pr.PID)
		for _, pp := range env.Profiles {
			prof := Profile{Dir: pp.Dir, Brain: pp.Store}
			id := conversationOf(prof, files)
			if id == "" {
				continue
			}
			// A helper process the CLI starts inherits the lock; the first
			// (lowest pid) holder is the CLI itself.
			if !seen[id] {
				seen[id] = true
				// The conversation's workspace is where the CLI was started,
				// which the pane may have left since.
				cwd := proc.Cwd(pr.PID)
				if cwd == "" {
					cwd = pr.PaneCwd
				}
				out = append(out, provider.Live{SessionID: id, Cwd: cwd, ProfileDir: pp.Dir, Path: TranscriptPath(prof, id), PID: pr.PID, Kind: "interactive", Status: transcript.StatusUnknown, StartedAt: proc.StartTime(pr.PID)})
			}
			break
		}
	}
	return out
}

func (Provider) List(p provider.Profile, minSize int64) ([]provider.Info, error) {
	infos, err := ListTranscripts(Profile{Dir: p.Dir, Brain: p.Store}, minSize)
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
	return provider.Info{SessionID: in.SessionID, Path: in.Path, Cwd: in.Cwd, GitBranch: in.GitBranch, Title: in.Title, LastPrompt: in.LastPrompt, Model: in.Model, StartedAt: in.StartedAt, UpdatedAt: in.UpdatedAt, Size: in.Size}
}

func (Provider) NewParser() transcript.Parser { return NewParser() }

// manualMode starts a session in the CLI's manual mode. --mode has no value
// for it, and without the flag the CLI starts in whatever its settings or
// the account default to, which can be auto. A session-only setting is the
// way to ask for it.
const manualMode = `--settings={"agentMode":""}`

// SpawnArgv builds `agy [--conversation id] (--mode m | --settings=…)
// [--model m] [--effort e] [--prompt-interactive=prompt]`.
//
// A request that names no mode gets the manual one: the app offers it as
// "ask before each tool", and starting in a mode that approves on its own
// instead would be a surprise.
//
// The prompt is attached to its flag: given as a separate argument, the CLI
// reads one that starts with a dash as another flag. Attached, it still
// refuses a prompt that is exactly one of its flags, so such a prompt gets a
// leading space, which the model ignores.
func (Provider) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	if req.Resume != "" {
		if !provider.SafeArg(req.Resume) {
			return nil, errors.New("bad resume id")
		}
		argv = append(argv, "--conversation", req.Resume)
	}
	switch req.PermissionMode {
	case "", modeDefault:
		argv = append(argv, manualMode)
	case modeAcceptEdits, modePlan, modeAuto:
		argv = append(argv, "--mode", req.PermissionMode)
	default:
		return nil, errors.New("bad permission mode")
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
		prompt := req.Prompt
		if strings.HasPrefix(prompt, "-") {
			prompt = " " + prompt
		}
		argv = append(argv, "--prompt-interactive="+prompt)
	}
	return argv, nil
}

func (Provider) Skills(profileDir, repo string) []provider.Skill { return Skills(profileDir, repo) }

// OwnsTranscript accepts the transcript of a conversation kept under one of
// the given homes or under ~/.gemini.
func (Provider) OwnsTranscript(profileDirs []string, path string) bool {
	if filepath.Base(path) != transcriptFile {
		return false
	}
	for _, d := range append(append([]string(nil), profileDirs...), DefaultProfileDir()) {
		brain, err := filepath.EvalSymlinks(filepath.Join(d, dataDir, "brain"))
		if err != nil {
			continue
		}
		if strings.HasPrefix(path, brain+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// ---- hooks ----

func (Provider) InstallHooks(profileDir, binary string, _ provider.HookOptions) (bool, string, error) {
	return InstallHooks(profileDir, binary)
}

func (Provider) UninstallHooks(profileDir string) (bool, error) { return UninstallHooks(profileDir) }

func (Provider) HooksInstalled(profileDir string) bool { return HooksInstalled(profileDir) }

// HookBinary implements provider.HookBinaryReporter.
func (Provider) HookBinary(profileDir string) string { return HookBinary(profileDir) }

func (Provider) DecodeHook(body []byte) (provider.HookEvent, error) { return DecodeHook(body) }

// EncodeDecision is never asked for: no hook carries a permission request.
func (Provider) EncodeDecision(provider.HookEvent, string) any { return map[string]any{} }
