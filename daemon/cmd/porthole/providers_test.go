package main

import (
	"os"
	"path/filepath"
	"testing"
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
