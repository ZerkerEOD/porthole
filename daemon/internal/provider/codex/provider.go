package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/hooks"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Name is the provider id of Codex.
const Name = "codex"

// Provider is the OpenAI Codex CLI integration.
type Provider struct{}

var (
	_ provider.Provider        = Provider{}
	_ provider.HookInstaller   = Provider{}
	_ provider.HookDecoder     = Provider{}
	_ provider.LegacyHookRoute = Provider{}
	_ provider.AccountReader   = Provider{}
	_ provider.UsageReader     = Provider{}
)

func (Provider) Name() string              { return Name }
func (Provider) Label() string             { return "Codex" }
func (Provider) DefaultBinary() string     { return "codex" }
func (Provider) DefaultProfileDir() string { return DefaultProfileDir() }

// Caps: Codex reports only the end of a turn (notify), so busy and idle come
// from the rollout file, and a new prompt is seen as the rollout turning busy.
func (Provider) Caps() provider.Caps {
	return provider.Caps{Hooks: true, TranscriptStatus: true, RateLimits: true, Efforts: efforts}
}

// Match recognises the native binary and the npm install ("node /path/codex").
func (Provider) Match(p proc.Process) bool {
	if p.Name == "codex" {
		return true
	}
	f := strings.Fields(p.Args)
	return len(f) >= 2 && p.Name == "node" && strings.HasSuffix(f[1], "/codex")
}

func (Provider) Profiles(extra []string, procs map[int]proc.Process) []provider.Profile {
	var out []provider.Profile
	for _, p := range Profiles(extra, procs) {
		out = append(out, provider.Profile{Dir: p.Dir, Store: p.Sessions})
	}
	return out
}

// Live maps each Codex process to the rollout file it writes.
func (Provider) Live(_ context.Context, env provider.LiveEnv) []provider.Live {
	var out []provider.Live
	for _, pr := range env.Procs {
		cwd := pr.PaneCwd
		if cwd == "" {
			cwd = proc.Cwd(pr.PID)
		}
		started := proc.StartTime(pr.PID)
		for _, pp := range env.Profiles {
			path := RolloutForPID(Profile{Dir: pp.Dir, Sessions: pp.Store}, pr.PID, cwd, started)
			if path == "" {
				continue
			}
			out = append(out, provider.Live{SessionID: SessionIDFromFilename(filepath.Base(path)), Cwd: cwd, ProfileDir: pp.Dir, Path: path, PID: pr.PID, Kind: "interactive", Status: transcript.StatusUnknown, StartedAt: started})
			break
		}
	}
	return out
}

func (Provider) List(p provider.Profile, minSize int64) ([]provider.Info, error) {
	infos, err := ListRollouts(Profile{Dir: p.Dir, Sessions: p.Store}, minSize)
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

// SpawnArgv builds `codex resume <id>` or `codex [--model m]
// [-c model_reasoning_effort=e] [-- prompt]`. A resumed session takes
// neither a model nor a prompt, and Codex has no permission mode flag. The
// effort has no flag of its own; -c overrides the configuration key for
// this run.
func (Provider) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	if req.Resume != "" {
		if !provider.SafeArg(req.Resume) {
			return nil, errors.New("bad resume id")
		}
		return append(argv, "resume", req.Resume), nil
	}
	if req.Model != "" {
		if !provider.SafeArg(req.Model) {
			return nil, errors.New("bad model")
		}
		argv = append(argv, "--model", req.Model)
	}
	if req.Effort != "" {
		if !effortRe.MatchString(req.Effort) {
			return nil, errors.New("bad effort")
		}
		argv = append(argv, "-c", "model_reasoning_effort="+req.Effort)
	}
	if req.Prompt != "" {
		argv = append(argv, "--", req.Prompt)
	}
	return argv, nil
}

func (Provider) Skills(profileDir, repo string) []provider.Skill { return Skills(profileDir, repo) }

// OwnsTranscript accepts a path inside the sessions directory of a given
// profile, of ~/.codex, or of the daemon's own CODEX_HOME.
func (Provider) OwnsTranscript(profileDirs []string, path string) bool {
	dirs := append([]string(nil), profileDirs...)
	if h, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(h, ".codex"))
	}
	if v := os.Getenv("CODEX_HOME"); v != "" {
		dirs = append(dirs, v)
	}
	for _, d := range dirs {
		store, err := filepath.EvalSymlinks(filepath.Join(d, "sessions"))
		if err != nil {
			continue
		}
		if strings.HasPrefix(path, store+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (Provider) AccountEmail(profileDir string) string { return AccountEmail(profileDir) }

// ---- hooks ----

// InstallHooks sets `notify` in config.toml. Codex has one notify slot; when
// it already runs something else the error wraps provider.ErrHookConflict.
func (Provider) InstallHooks(profileDir, binary string, _ provider.HookOptions) (bool, string, error) {
	changed, err := hooks.InstallCodex(profileDir, binary)
	if errors.Is(err, hooks.ErrNotifyTaken) {
		err = fmt.Errorf("%w: %w", provider.ErrHookConflict, err)
	}
	return changed, filepath.Join(profileDir, "config.toml"), err
}

func (Provider) UninstallHooks(profileDir string) (bool, error) {
	return hooks.UninstallCodex(profileDir)
}

func (Provider) HooksInstalled(profileDir string) bool { return hooks.CodexInstalled(profileDir) }

// HookBinary implements provider.HookBinaryReporter.
func (Provider) HookBinary(profileDir string) string { return hooks.CodexBinary(profileDir) }

// LegacyHookRoute is the path `porthole codex-notify` posts to.
func (Provider) LegacyHookRoute() string { return "/codex-notify" }

// DecodeHook maps a notify payload: Codex calls notify when a turn ends.
// The payload names the thread but no rollout file, so it never registers a
// session; it only updates one the scanner already knows.
func (Provider) DecodeHook(body []byte) (provider.HookEvent, error) {
	var n struct {
		Type                 string `json:"type"`
		ThreadID             string `json:"thread-id"`
		LastAssistantMessage string `json:"last-assistant-message"`
		Cwd                  string `json:"cwd"`
	}
	if json.Unmarshal(body, &n) != nil {
		return provider.HookEvent{}, provider.ErrHookPayload
	}
	return provider.HookEvent{Kind: provider.HookStop, Name: n.Type, SessionID: n.ThreadID, Cwd: n.Cwd, Message: firstLine(n.LastAssistantMessage, 140)}, nil
}

// EncodeDecision is never asked for: notify carries no permission request.
func (Provider) EncodeDecision(provider.HookEvent, string) any { return map[string]any{} }
