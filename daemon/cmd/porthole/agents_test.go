package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// agentConfig writes a configuration with one agent built on Claude Code
// into a home of its own and points the command line at it.
func agentConfig(t *testing.T, extra string) (home string) {
	t.Helper()
	home = t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(home, ".config", "porthole")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	text := "[[agent]]\nid = \"chamber\"\nlabel = \"Qwen (Chamber)\"\nbase = \"claude\"\nhome = \"~/.claude-q\"\n" + extra
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	flagConfig = ""
	// Leave the providers as the other tests expect them.
	t.Cleanup(func() { _, _ = provider.Configure(nil) })
	return home
}

func TestLoadConfigRegistersTheAgents(t *testing.T) {
	home := agentConfig(t, "")
	if _, err := loadConfig(); err != nil {
		t.Fatal(err)
	}
	p, ok := provider.Get("chamber")
	if !ok || provider.BaseOf(p) != "claude" || p.Label() != "Qwen (Chamber)" || p.DefaultProfileDir() != filepath.Join(home, ".claude-q") {
		t.Fatalf("chamber = %v %v", p, ok)
	}
	if !strings.Contains(providerNames(), "claude|chamber|") {
		t.Errorf("an agent follows its base: %s", providerNames())
	}

	// A base that cannot have agents is an error that names the file.
	agentConfig(t, "\n[[agent]]\nid = \"other\"\nbase = \"copilot\"\nhome = \"~/.cp2\"\n")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "config.toml") || !strings.Contains(err.Error(), "other") {
		t.Errorf("err = %v", err)
	}
	// A home that shares Claude Code's sessions is left out, with a warning.
	home = agentConfig(t, "\n[[agent]]\nid = \"oldseat\"\nbase = \"claude\"\nhome = \"~/.claude1\"\n")
	for _, d := range []string{".claude/projects", ".claude1"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, ".claude/projects"), filepath.Join(home, ".claude1/projects")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err != nil {
		t.Fatal(err)
	}
	if _, ok := provider.Get("oldseat"); ok || len(agentWarnings) != 1 || !strings.Contains(agentWarnings[0], "oldseat") {
		t.Errorf("oldseat registered=%v warnings=%q", ok, agentWarnings)
	}
}

// Hooks go into an agent's home only when the agent is named: a plain run
// is about the built-in agents, as it was before there were others.
func TestHooksForAnAgentAreAskedForByName(t *testing.T) {
	home := agentConfig(t, "")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(c func() error) {
		t.Helper()
		if err := c(); err != nil {
			t.Fatal(err)
		}
	}
	install := func(args ...string) func() error {
		return func() error { c := installHooksCmd(); c.SetArgs(args); return c.Execute() }
	}
	uninstall := func(args ...string) func() error {
		return func() error { c := uninstallHooksCmd(); c.SetArgs(args); return c.Execute() }
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(home, rel))
		return err == nil
	}
	own, agent := ".claude/settings.json", ".claude-q/settings.json"

	run(install())
	if !exists(own) || exists(agent) {
		t.Fatalf("a plain run: claude=%v chamber=%v", exists(own), exists(agent))
	}
	run(uninstall())
	hi, _ := hookInstallerOf(t, "claude")
	if hi.HooksInstalled(filepath.Join(home, ".claude")) {
		t.Fatal("uninstall left Claude Code's hooks")
	}

	run(install("--agent", "chamber"))
	if !exists(agent) || hi.HooksInstalled(filepath.Join(home, ".claude")) {
		t.Fatalf("--agent chamber: chamber=%v, and Claude Code's own hooks=%v", exists(agent), hi.HooksInstalled(filepath.Join(home, ".claude")))
	}
	if !hi.HooksInstalled(filepath.Join(home, ".claude-q")) {
		t.Error("the agent's home has no hooks")
	}
	// A plain uninstall leaves the agent's; naming it removes them.
	run(uninstall())
	if !hi.HooksInstalled(filepath.Join(home, ".claude-q")) {
		t.Error("a plain uninstall removed the agent's hooks")
	}
	run(uninstall("--agent", "chamber"))
	if hi.HooksInstalled(filepath.Join(home, ".claude-q")) {
		t.Error("--agent chamber did not remove the agent's hooks")
	}

	if err := install("--agent", "nobody")(); err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Errorf("an unknown agent: err = %v", err)
	}
	if err := install("--agent", "claude")(); err == nil {
		t.Error("a built-in agent was accepted as --agent")
	}
}

// A place sessions are started in that is not a git repository is added
// with --folder; without it the command says how.
func TestAddAFolderThatIsNotARepository(t *testing.T) {
	home := t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	flagConfig = ""
	t.Cleanup(func() { _, _ = provider.Configure(nil) })
	work := filepath.Join(home, "Engagements")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error { c := addCmd(); c.SetArgs(args); return c.Execute() }

	if err := run("--yes", work); err == nil || !strings.Contains(err.Error(), "--folder") {
		t.Fatalf("a folder that is not a repository, without --folder: %v", err)
	}
	if err := run("--yes", "--folder", work); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "porthole", "repos.toml"))
	if err != nil || !strings.Contains(string(b), work) {
		t.Fatalf("repos.toml = %q (%v)", b, err)
	}
	cfg, err := loadConfig()
	if err != nil || len(cfg.Repos) != 1 || cfg.Repos[0] != work {
		t.Fatalf("repos = %v (%v)", cfg.Repos, err)
	}
	if err := run("--yes", "--folder", "--workspace", work); err == nil {
		t.Error("--folder and --workspace together were accepted")
	}
}
