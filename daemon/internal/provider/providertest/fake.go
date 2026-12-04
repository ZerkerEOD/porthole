package providertest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Fake is a provider with no CLI behind it. Its sessions are whatever
// Running returns, and its transcripts are files of transcript.Event JSON,
// one event per line, named <session id>.jsonl under <Home>/sessions. The
// first event of a transcript may be a meta event whose Meta carries "cwd"
// and "title".
type Fake struct {
	ID string
	// Home is the fake CLI's home directory; $HOME/.<ID> when empty.
	Home  string
	CapsV provider.Caps
	// ProcName is the process name Match accepts; the ID when empty.
	ProcName string
	// Running is called by Live.
	Running func(env provider.LiveEnv) []provider.Live
}

var _ provider.Provider = (*Fake)(nil)

func (f *Fake) Name() string          { return f.ID }
func (f *Fake) Label() string         { return strings.ToUpper(f.ID[:1]) + f.ID[1:] }
func (f *Fake) DefaultBinary() string { return f.ID }
func (f *Fake) DefaultProfileDir() string {
	if f.Home != "" {
		return f.Home
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "."+f.ID)
}
func (f *Fake) Caps() provider.Caps { return f.CapsV }

func (f *Fake) Match(p proc.Process) bool {
	name := f.ProcName
	if name == "" {
		name = f.ID
	}
	return p.Name == name
}

// Store is the directory the fake keeps its transcripts in.
func (f *Fake) Store() string { return filepath.Join(f.DefaultProfileDir(), "sessions") }

// TranscriptPath is where the transcript of a session lives.
func (f *Fake) TranscriptPath(id string) string { return filepath.Join(f.Store(), id+".jsonl") }

// WriteTranscript stores events as the transcript of a session.
func (f *Fake) WriteTranscript(id string, evs ...transcript.Event) (string, error) {
	if err := os.MkdirAll(f.Store(), 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, ev := range evs {
		line, err := json.Marshal(ev)
		if err != nil {
			return "", err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	path := f.TranscriptPath(id)
	return path, os.WriteFile(path, []byte(b.String()), 0o644)
}

func (f *Fake) Profiles([]string, map[int]proc.Process) []provider.Profile {
	real, err := filepath.EvalSymlinks(f.Store())
	if err != nil {
		return nil
	}
	return []provider.Profile{{Dir: f.DefaultProfileDir(), Store: real}}
}

func (f *Fake) Live(_ context.Context, env provider.LiveEnv) []provider.Live {
	if f.Running == nil {
		return nil
	}
	return f.Running(env)
}

func (f *Fake) List(p provider.Profile, minSize int64) ([]provider.Info, error) {
	ents, err := os.ReadDir(p.Store)
	if err != nil {
		return nil, err
	}
	var out []provider.Info
	for _, e := range ents {
		st, err := e.Info()
		if err != nil || e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") || st.Size() < minSize {
			continue
		}
		out = append(out, provider.Info{Path: filepath.Join(p.Store, e.Name()), SessionID: strings.TrimSuffix(e.Name(), ".jsonl"), Size: st.Size(), UpdatedAt: st.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (f *Fake) Summarize(path string) (*provider.Info, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	in := &provider.Info{Path: path, SessionID: strings.TrimSuffix(filepath.Base(path), ".jsonl"), Size: st.Size(), UpdatedAt: st.ModTime()}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var ev transcript.Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case transcript.TypeMeta:
			if v, ok := ev.Meta["cwd"].(string); ok {
				in.Cwd = v
			}
			if v, ok := ev.Meta["title"].(string); ok {
				in.Title = v
			}
		case transcript.TypeUser:
			in.LastPrompt = ev.Text
		}
		if ev.Model != "" {
			in.Model = ev.Model
		}
		if in.StartedAt.IsZero() {
			in.StartedAt = ev.TS
		}
	}
	if in.Title == "" {
		in.Title = in.SessionID
	}
	return in, nil
}

type fakeParser struct{}

func (fakeParser) ParseLine(line []byte) ([]transcript.Event, error) {
	var ev transcript.Event
	if err := json.Unmarshal(line, &ev); err != nil || ev.Type == "" {
		return nil, err
	}
	return []transcript.Event{ev}, nil
}

func (f *Fake) NewParser() transcript.Parser { return fakeParser{} }

// SpawnArgv builds `<binary> [--resume id] [--mode m] [--model m]
// [--effort e] [-- prompt]`.
func (f *Fake) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	for _, a := range []struct{ flag, val string }{{"--resume", req.Resume}, {"--mode", req.PermissionMode}, {"--model", req.Model}, {"--effort", req.Effort}} {
		if a.val == "" {
			continue
		}
		if !provider.SafeArg(a.val) {
			return nil, errors.New("bad " + strings.TrimPrefix(a.flag, "--"))
		}
		argv = append(argv, a.flag, a.val)
	}
	if req.Prompt != "" {
		argv = append(argv, "--", req.Prompt)
	}
	return argv, nil
}

func (f *Fake) Skills(profileDir, repo string) []provider.Skill {
	out := provider.SkillDirs(filepath.Join(profileDir, "skills"), "user", f.ID)
	out = append(out, provider.Skill{Name: "help", Source: "builtin", Provider: f.ID})
	return out
}

func (f *Fake) OwnsTranscript(profileDirs []string, path string) bool {
	for _, d := range append([]string{f.DefaultProfileDir()}, profileDirs...) {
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

// FakeHooks is a Fake whose CLI posts hook events: JSON objects
// {"event": <a provider.Hook* kind>, "session": id, "transcript": path,
// "cwd": dir, "mode": m, "tool": name, "input": {...}, "message": text}.
// Its "configuration" is the file <home>/hooks.txt holding the binary path.
type FakeHooks struct{ *Fake }

var (
	_ provider.HookInstaller = FakeHooks{}
	_ provider.HookDecoder   = FakeHooks{}
)

func (f FakeHooks) hookFile(dir string) string { return filepath.Join(dir, "hooks.txt") }

func (f FakeHooks) InstallHooks(dir, binary string, _ provider.HookOptions) (bool, string, error) {
	file := f.hookFile(dir)
	if b, err := os.ReadFile(file); err == nil && string(b) == binary+"\n" {
		return false, file, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, file, err
	}
	return true, file, os.WriteFile(file, []byte(binary+"\n"), 0o600)
}

func (f FakeHooks) UninstallHooks(dir string) (bool, error) {
	err := os.Remove(f.hookFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (f FakeHooks) HooksInstalled(dir string) bool {
	_, err := os.Stat(f.hookFile(dir))
	return err == nil
}

func (f FakeHooks) DecodeHook(body []byte) (provider.HookEvent, error) {
	var in struct {
		Event      string         `json:"event"`
		Session    string         `json:"session"`
		Transcript string         `json:"transcript"`
		Cwd        string         `json:"cwd"`
		Mode       string         `json:"mode"`
		Tool       string         `json:"tool"`
		Input      map[string]any `json:"input"`
		Message    string         `json:"message"`
	}
	if json.Unmarshal(body, &in) != nil {
		return provider.HookEvent{}, provider.ErrHookPayload
	}
	return provider.HookEvent{Kind: in.Event, Name: in.Event, SessionID: in.Session, TranscriptPath: in.Transcript, Cwd: in.Cwd, Mode: in.Mode, Tool: in.Tool, ToolInput: in.Input, Message: in.Message}, nil
}

func (f FakeHooks) EncodeDecision(_ provider.HookEvent, behavior string) any {
	return map[string]any{"fake_decision": behavior}
}
