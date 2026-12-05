package copilot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Name is the provider id of GitHub Copilot CLI.
const Name = "copilot"

// Provider is the GitHub Copilot CLI integration.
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
func (Provider) Label() string             { return "Copilot" }
func (Provider) DefaultBinary() string     { return "copilot" }
func (Provider) DefaultProfileDir() string { return DefaultProfileDir() }

// Modes a session can be in, as the CLI's --mode flag names them. The first
// is the one that asks before each command or edit.
const (
	modeInteractive = "interactive"
	modePlan        = "plan"
	modeAutopilot   = "autopilot"
)

// Caps: hooks report prompts, turn ends and permission requests, which the
// daemon can answer; the event log says the same for a home without hooks.
// The terminal screen gives the mode, the prompt the CLI draws when the
// hook gave no answer, and a turn that was interrupted (no hook runs then).
func (Provider) Caps() provider.Caps {
	return provider.Caps{
		Hooks:            true,
		Approvals:        true,
		Modes:            []string{modeInteractive, modePlan, modeAutopilot},
		Efforts:          efforts,
		ModeSwitch:       true,
		PromptHook:       true,
		TranscriptStatus: true,
		Screen:           true,
	}
}

func (Provider) Match(p proc.Process) bool { return match(p) }

func (Provider) Profiles(extra []string, procs map[int]proc.Process) []provider.Profile {
	var out []provider.Profile
	for _, p := range Profiles(extra, procs) {
		out = append(out, provider.Profile{Dir: p.Dir, Store: p.State})
	}
	return out
}

// Live maps each CLI process to the session whose folder holds its lock. A
// session exists from the moment the CLI starts; its event log appears with
// the first prompt.
func (Provider) Live(_ context.Context, env provider.LiveEnv) []provider.Live {
	var out []provider.Live
	seen := map[string]bool{}
	for _, pr := range env.Procs {
		for _, pp := range env.Profiles {
			prof := Profile{Dir: pp.Dir, State: pp.Store}
			id := SessionForPID(prof, pr.PID)
			if id == "" {
				continue
			}
			if !seen[id] {
				seen[id] = true
				w := readWorkspace(filepath.Join(prof.State, id))
				cwd := w.Cwd
				if cwd == "" {
					cwd = proc.Cwd(pr.PID)
				}
				if cwd == "" {
					cwd = pr.PaneCwd
				}
				out = append(out, provider.Live{SessionID: id, Cwd: cwd, ProfileDir: pp.Dir, Path: EventsPath(prof, id), PID: pr.PID, Kind: "interactive", Title: firstLine(w.Name, 120), Status: transcript.StatusUnknown, StartedAt: proc.StartTime(pr.PID)})
			}
			break
		}
	}
	return out
}

func (Provider) List(p provider.Profile, minSize int64) ([]provider.Info, error) {
	infos, err := ListSessions(Profile{Dir: p.Dir, State: p.Store}, minSize)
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

// SpawnArgv builds `copilot [--resume=id] [--mode m] [--model m]
// [--reasoning-effort e] [--interactive=prompt]`.
//
// A new session always gets a mode, the asking one when none was requested:
// left alone the CLI starts in the user's `defaultMode`, which can be
// autopilot. A resumed session keeps its own mode unless one is asked for.
//
// The id and the prompt are attached to their flags: --resume takes its
// value optionally, and the CLI refuses a separate value that starts with a
// dash.
func (Provider) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	if req.Resume != "" {
		if !provider.SafeArg(req.Resume) {
			return nil, errors.New("bad resume id")
		}
		argv = append(argv, "--resume="+req.Resume)
	}
	switch req.PermissionMode {
	case "":
		if req.Resume == "" {
			argv = append(argv, "--mode", modeInteractive)
		}
	case modeInteractive, modePlan, modeAutopilot:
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
		argv = append(argv, "--reasoning-effort", req.Effort)
	}
	if req.Prompt != "" {
		argv = append(argv, "--interactive="+req.Prompt)
	}
	return argv, nil
}

func (Provider) Skills(profileDir, repo string) []provider.Skill { return Skills(profileDir, repo) }

// OwnsTranscript accepts the event log of a session kept under one of the
// given homes, ~/.copilot or the daemon's own COPILOT_HOME.
func (Provider) OwnsTranscript(profileDirs []string, path string) bool {
	if filepath.Base(path) != eventsFile {
		return false
	}
	for _, d := range append(append([]string(nil), profileDirs...), DefaultProfileDir()) {
		state, err := filepath.EvalSymlinks(filepath.Join(d, stateDir))
		if err != nil {
			continue
		}
		if strings.HasPrefix(path, state+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// ---- hooks ----

func (Provider) InstallHooks(profileDir, binary string, opt provider.HookOptions) (bool, string, error) {
	return InstallHooks(profileDir, binary, opt.PermissionTimeoutS)
}

func (Provider) UninstallHooks(profileDir string) (bool, error) { return UninstallHooks(profileDir) }

func (Provider) HooksInstalled(profileDir string) bool { return HooksInstalled(profileDir) }

// HookBinary implements provider.HookBinaryReporter.
func (Provider) HookBinary(profileDir string) string { return HookBinary(profileDir) }

func (Provider) DecodeHook(body []byte) (provider.HookEvent, error) { return DecodeHook(body) }

func (Provider) EncodeDecision(ev provider.HookEvent, behavior string) any {
	return EncodeDecision(ev, behavior)
}
