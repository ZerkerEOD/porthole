package core

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
)

// fakeTmux writes a stand-in tmux that records every invocation (arguments
// joined by the unit separator, one invocation per line) and answers
// new-session with a pane id. It returns the binary and the log path.
func fakeTmux(t *testing.T) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "tmux"), filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\037' \"$a\" >> '" + log + "'; done\n" +
		"printf '\\n' >> '" + log + "'\n" +
		"case \"$1\" in new-session) echo '%1';; esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

// spawnedArgv returns what the last recorded new-session ran after "--".
func spawnedArgv(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		args := strings.Split(strings.TrimSuffix(line, "\x1f"), "\x1f")
		if len(args) == 0 || args[0] != "new-session" {
			continue
		}
		for i, a := range args {
			if a == "--" {
				argv = args[i+1:]
				break
			}
		}
	}
	return argv
}

// spawnRegistry is a registry whose tmux is the recorder and whose only
// workspace is a temporary directory holding one repository.
func spawnRegistry(t *testing.T) (r *Registry, repo, log string) {
	t.Helper()
	bin, log := fakeTmux(t)
	ws := t.TempDir()
	repo = filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	cfg.Workspaces = []string{ws}
	return New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))), repo, log
}

func TestSpawnArgv(t *testing.T) {
	cases := []struct {
		name string
		req  SpawnRequest
		want []string
	}{
		{"claude bare", SpawnRequest{Provider: "claude"}, []string{"claude"}},
		{"claude prompt", SpawnRequest{Provider: "claude", Prompt: "fix the bug"}, []string{"claude", "--", "fix the bug"}},
		{"claude resume", SpawnRequest{Provider: "claude", Resume: "0a1b-2c3d"}, []string{"claude", "--resume", "0a1b-2c3d"}},
		{"claude mode", SpawnRequest{Provider: "claude", PermissionMode: "plan"}, []string{"claude", "--permission-mode", "plan"}},
		{"claude model", SpawnRequest{Provider: "claude", Model: "opus[1m]"}, []string{"claude", "--model", "opus[1m]"}},
		{"claude all", SpawnRequest{Provider: "claude", Resume: "abc", PermissionMode: "acceptEdits", Model: "sonnet", Prompt: "-n go"},
			[]string{"claude", "--resume", "abc", "--permission-mode", "acceptEdits", "--model", "sonnet", "--", "-n go"}},
		{"claude effort", SpawnRequest{Provider: "claude", Model: "fable", Effort: "xhigh", Prompt: "go"}, []string{"claude", "--model", "fable", "--effort", "xhigh", "--", "go"}},
		{"codex effort", SpawnRequest{Provider: "codex", Model: "gpt-5", Effort: "high"}, []string{"codex", "--model", "gpt-5", "-c", "model_reasoning_effort=high"}},
		{"codex bare", SpawnRequest{Provider: "codex"}, []string{"codex"}},
		{"codex prompt", SpawnRequest{Provider: "codex", Prompt: "fix the bug"}, []string{"codex", "--", "fix the bug"}},
		{"codex model and prompt", SpawnRequest{Provider: "codex", Model: "gpt-5", Prompt: "hi"}, []string{"codex", "--model", "gpt-5", "--", "hi"}},
		{"codex resume", SpawnRequest{Provider: "codex", Resume: "0a1b-2c3d"}, []string{"codex", "resume", "0a1b-2c3d"}},
		// A resumed Codex session takes neither a model nor a prompt.
		{"codex resume drops model and prompt", SpawnRequest{Provider: "codex", Resume: "abc", Model: "gpt-5", Prompt: "hi"}, []string{"codex", "resume", "abc"}},
		// Codex has no permission mode flag; the request field is ignored.
		{"codex ignores mode", SpawnRequest{Provider: "codex", PermissionMode: "plan"}, []string{"codex"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, repo, log := spawnRegistry(t)
			c.req.Dir = repo
			ph, err := r.Spawn(context.Background(), c.req)
			if err != nil {
				t.Fatal(err)
			}
			if got := spawnedArgv(t, log); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("argv = %q, want %q", got, c.want)
			}
			if want := c.req.Provider + ":pending:%1"; ph.Key != want {
				t.Fatalf("placeholder key = %q, want %q", ph.Key, want)
			}
			if !ph.Pending || !ph.Spawned || !ph.Running || !ph.Controllable || ph.PaneID != "%1" || ph.Provider != c.req.Provider {
				t.Fatalf("placeholder = %+v", ph)
			}
			if !strings.HasPrefix(ph.TmuxSession, "ph-"+c.req.Provider+"-") {
				t.Fatalf("tmux session = %q", ph.TmuxSession)
			}
		})
	}
}

func TestSpawnConfiguredBinary(t *testing.T) {
	r, repo, log := spawnRegistry(t)
	r.cfg.Claude.Binary = "/opt/claude/bin/claude"
	r.cfg.Codex.Binary = "/opt/codex"
	if _, err := r.Spawn(context.Background(), SpawnRequest{Provider: "claude", Dir: repo}); err != nil {
		t.Fatal(err)
	}
	if got := spawnedArgv(t, log); !reflect.DeepEqual(got, []string{"/opt/claude/bin/claude"}) {
		t.Fatalf("claude argv = %q", got)
	}
	if _, err := r.Spawn(context.Background(), SpawnRequest{Provider: "codex", Dir: repo}); err != nil {
		t.Fatal(err)
	}
	if got := spawnedArgv(t, log); !reflect.DeepEqual(got, []string{"/opt/codex"}) {
		t.Fatalf("codex argv = %q", got)
	}
}

func TestSpawnPlaceholderMode(t *testing.T) {
	// The mode a Claude Code session starts in is the one its home's
	// settings name: the test must not read those of whoever runs it.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	cases := []struct {
		req  SpawnRequest
		want string
	}{
		{SpawnRequest{Provider: "claude"}, ModeDefault},
		{SpawnRequest{Provider: "claude", PermissionMode: "plan"}, "plan"},
		{SpawnRequest{Provider: "codex"}, ""},
		{SpawnRequest{Provider: "codex", PermissionMode: "plan"}, ""},
	}
	for _, c := range cases {
		r, repo, _ := spawnRegistry(t)
		c.req.Dir = repo
		ph, err := r.Spawn(context.Background(), c.req)
		if err != nil {
			t.Fatal(err)
		}
		if ph.PermissionMode != c.want {
			t.Errorf("%+v: placeholder mode = %q, want %q", c.req, ph.PermissionMode, c.want)
		}
	}

	// A home whose settings start sessions in another mode: a session
	// started with none asked for is shown in that one.
	other := t.TempDir()
	t.Setenv("HOME", other)
	if err := os.MkdirAll(filepath.Join(other, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".claude", "settings.json"), []byte(`{"permissions":{"defaultMode":"auto"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, repo, _ := spawnRegistry(t)
	ph, err := r.Spawn(context.Background(), SpawnRequest{Provider: "claude", Dir: repo})
	if err != nil || ph.PermissionMode != ModeAuto {
		t.Errorf("with defaultMode auto: placeholder mode = %q (%v)", ph.PermissionMode, err)
	}
}

func TestSpawnRefusals(t *testing.T) {
	off := false
	cases := []struct {
		name string
		req  SpawnRequest
		prep func(r *Registry)
	}{
		{"unknown provider", SpawnRequest{Provider: "gpt"}, nil},
		{"empty provider", SpawnRequest{}, nil},
		{"claude disabled", SpawnRequest{Provider: "claude"}, func(r *Registry) { r.cfg.Claude.Enabled = &off }},
		{"codex disabled", SpawnRequest{Provider: "codex"}, func(r *Registry) { r.cfg.Codex.Enabled = &off }},
		{"claude resume with a space", SpawnRequest{Provider: "claude", Resume: "abc def"}, nil},
		{"claude resume with a shell character", SpawnRequest{Provider: "claude", Resume: "abc;id"}, nil},
		{"claude mode with a flag", SpawnRequest{Provider: "claude", PermissionMode: "plan --dangerously-skip-permissions"}, nil},
		// The CLI has these modes; the agent does not offer them.
		{"claude mode it does not offer", SpawnRequest{Provider: "claude", PermissionMode: "bypassPermissions"}, nil},
		{"claude mode that refuses every prompt", SpawnRequest{Provider: "claude", PermissionMode: "dontAsk"}, nil},
		{"copilot mode of another agent", SpawnRequest{Provider: "copilot", PermissionMode: "acceptEdits"}, nil},
		// A value that starts with a dash would be read as another flag.
		{"claude resume that is a flag", SpawnRequest{Provider: "claude", Resume: "--dangerously-skip-permissions"}, nil},
		{"claude model that is a flag", SpawnRequest{Provider: "claude", Model: "-p"}, nil},
		{"codex resume that is a flag", SpawnRequest{Provider: "codex", Resume: "--yolo"}, nil},
		{"claude model too long", SpawnRequest{Provider: "claude", Model: strings.Repeat("m", 65)}, nil},
		{"codex resume with a slash", SpawnRequest{Provider: "codex", Resume: "../x"}, nil},
		{"codex model with a quote", SpawnRequest{Provider: "codex", Model: "gpt'5"}, nil},
		{"claude effort it does not have", SpawnRequest{Provider: "claude", Effort: "ultra"}, nil},
		{"claude effort that is a flag", SpawnRequest{Provider: "claude", Effort: "--dangerously-skip-permissions"}, nil},
		{"codex effort with a config key", SpawnRequest{Provider: "codex", Effort: "high\nsandbox_mode=danger-full-access"}, nil},
		{"codex effort no model lists", SpawnRequest{Provider: "codex", Effort: "ultra"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, repo, log := spawnRegistry(t)
			if c.prep != nil {
				c.prep(r)
			}
			c.req.Dir = repo
			if _, err := r.Spawn(context.Background(), c.req); err == nil {
				t.Fatal("spawn accepted")
			}
			if _, err := os.Stat(log); err == nil {
				if argv := spawnedArgv(t, log); argv != nil {
					t.Fatalf("tmux was started with %q", argv)
				}
			}
			if n := len(r.Sessions()); n != 0 {
				t.Fatalf("%d sessions after a refused spawn", n)
			}
		})
	}
}

func TestSpawnOutsideWorkspace(t *testing.T) {
	r, _, log := spawnRegistry(t)
	if _, err := r.Spawn(context.Background(), SpawnRequest{Provider: "claude", Dir: t.TempDir()}); err == nil {
		t.Fatal("spawn outside the workspace accepted")
	}
	if _, err := os.Stat(log); err == nil {
		if argv := spawnedArgv(t, log); argv != nil {
			t.Fatalf("tmux was started with %q", argv)
		}
	}
}
