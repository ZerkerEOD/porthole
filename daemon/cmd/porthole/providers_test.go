package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
)

// install-hooks must not create configuration for an agent CLI that is not
// on the machine, and must still do so when asked by name or once the CLI
// is there.
func TestInstallHooksSkipsAbsentAgents(t *testing.T) {
	home := t.TempDir()
	bin := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", bin)
	flagConfig = ""
	run := func(args ...string) {
		t.Helper()
		c := installHooksCmd()
		c.SetArgs(args)
		if err := c.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(home, rel))
		return err == nil
	}
	files := []string{".claude/settings.json", ".codex/config.toml", ".gemini/config/hooks.json"}

	run()
	for _, f := range files {
		if exists(f) {
			t.Errorf("%s was created with no agent installed", f)
		}
	}

	// A home that already holds sessions counts, as does a command on PATH.
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run()
	if !exists(files[0]) || exists(files[1]) || !exists(files[2]) {
		t.Errorf("after Claude Code ran and agy was installed: claude=%v codex=%v antigravity=%v", exists(files[0]), exists(files[1]), exists(files[2]))
	}

	// Naming a home installs whatever is there.
	other := t.TempDir()
	run("--codex-home", other)
	if _, err := os.Stat(filepath.Join(other, "config.toml")); err != nil {
		t.Errorf("--codex-home did not install: %v", err)
	}
}

func TestWithEvent(t *testing.T) {
	out, ok := withEvent([]byte(`{"sessionId":"s1","toolInput":{"command":"ls"}}`), "permissionRequest")
	if !ok {
		t.Fatal("refused a JSON object")
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil || got["porthole_event"] != "permissionRequest" || got["sessionId"] != "s1" || got["toolInput"].(map[string]any)["command"] != "ls" {
		t.Fatalf("payload = %s (%v)", out, err)
	}
	// A payload that already names an event cannot keep its own.
	out, _ = withEvent([]byte(`{"porthole_event":"agentStop"}`), "sessionEnd")
	if string(out) != `{"porthole_event":"sessionEnd"}` {
		t.Fatalf("payload = %s", out)
	}
	for _, bad := range []string{"", "null", "[1]", `"x"`, "{"} {
		if _, ok := withEvent([]byte(bad), "x"); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

// The hook command must outwait the daemon's hold on a permission request,
// or the phone's answer arrives after the command has given up.
func TestHookTimeout(t *testing.T) {
	cfg := config.Default()
	cfg.Hooks.PermissionTimeoutS = 90
	for body, want := range map[string]time.Duration{
		`{"hook_event_name":"PermissionRequest","tool_name":"Bash"}`:            95 * time.Second,
		`{"hookName":"permissionRequest","porthole_event":"permissionRequest"}`: 95 * time.Second,
		`{"hook_event_name":"Stop"}`:                                            30 * time.Second,
		`{"porthole_event":"agentStop"}`:                                        30 * time.Second,
	} {
		if got := hookTimeout(cfg, []byte(body)); got != want {
			t.Errorf("hookTimeout(%s) = %s, want %s", body, got, want)
		}
	}
	if got := hookTimeout(nil, []byte(`{"hookName":"permissionRequest"}`)); got != 30*time.Second {
		t.Errorf("without a configuration: %s", got)
	}
}

func TestInCrabittySession(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, tc := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"CRABITTY_SESSION": "/run/s.sock,3,1", "CRABITTY_PANE": "12"}, true},
		// A tmux started inside a Crabitty pane: the agent goes in tmux.
		{map[string]string{"CRABITTY_SESSION": "/run/s.sock,3,1", "CRABITTY_PANE": "12", "TMUX": "/tmp/tmux-1000/default,1,0"}, false},
		// An ordinary Crabitty window is not a session.
		{map[string]string{"TERM_PROGRAM": "crabitty", "CRABITTY_WINDOW": "default-1"}, false},
		{map[string]string{"CRABITTY_SESSION": "/run/s.sock,3,1"}, false},
		{map[string]string{}, false},
	} {
		if got := inCrabittySession(env(tc.env)); got != tc.want {
			t.Errorf("inCrabittySession(%v) = %v", tc.env, got)
		}
	}
}
