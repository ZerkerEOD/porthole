package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func TestDefaultStatusLine(t *testing.T) {
	for in, want := range map[string]string{
		`{"model":{"display_name":"Opus","id":"claude-opus"},"workspace":{"current_dir":"/home/me/porthole"},"rate_limits":{"five_hour":{"used_percentage":23.5},"seven_day":{"used_percentage":41.2}}}`: "Opus · porthole · 5h 24% · week 41%",
		`{"model":{"id":"qwen3.8-flash-next"},"cwd":"/w/repo"}`:                               "qwen3.8-flash-next · repo",
		`{"model":{"display_name":"Opus"},"rate_limits":{"seven_day":{"used_percentage":0}}}`: "Opus · week 0%",
		// Never an empty line: that blanks the status line.
		`{}`:       "porthole",
		`not json`: "porthole",
		``:         "porthole",
	} {
		if got := defaultStatusLine([]byte(in)); got != want {
			t.Errorf("%s\n got %q\nwant %q", in, got, want)
		}
	}
}

// The status line goes into the homes that are asked for and comes out
// again, and a refresh only touches a home that has it.
func TestStatusLineInstallCommands(t *testing.T) {
	home := agentConfig(t, "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	run := func(c func() error) {
		t.Helper()
		if err := c(); err != nil {
			t.Fatal(err)
		}
	}
	install := func(args ...string) func() error {
		return func() error { c := installStatusLineCmd(); c.SetArgs(args); return c.Execute() }
	}
	uninstall := func(args ...string) func() error {
		return func() error { c := uninstallStatusLineCmd(); c.SetArgs(args); return c.Execute() }
	}
	var sl provider.StatusLine
	for _, p := range provider.All() {
		if p.Name() == "claude" {
			sl = p.(provider.StatusLine)
		}
	}
	own, agent := filepath.Join(home, ".claude"), filepath.Join(home, ".claude-q")

	// A CLI that was never run here gets no home made for it.
	run(install())
	if _, err := os.Stat(own); err == nil {
		t.Fatal("a home was created for a CLI that was never run")
	}
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	run(install())
	if !sl.StatusLineInstalled(own) || sl.StatusLineInstalled(agent) {
		t.Fatalf("a plain run: claude=%v chamber=%v", sl.StatusLineInstalled(own), sl.StatusLineInstalled(agent))
	}
	b, _ := os.ReadFile(filepath.Join(own, "settings.json"))
	if !strings.Contains(string(b), "statusline --provider claude") {
		t.Errorf("settings = %s", b)
	}
	run(install("--agent", "chamber"))
	if !sl.StatusLineInstalled(agent) {
		t.Error("--agent chamber did not install")
	}

	// A refresh points an installed one at the new binary and leaves a
	// home without it alone.
	other := t.TempDir()
	run(uninstall("--agent", "chamber"))
	refreshStatusLines("/opt/new/porthole")
	if sl.StatusLineBinary(own) != "/opt/new/porthole" {
		t.Errorf("after a refresh the command runs %q", sl.StatusLineBinary(own))
	}
	if sl.StatusLineInstalled(agent) || sl.StatusLineInstalled(other) {
		t.Error("a refresh installed where there was none")
	}

	run(install("--claude-home", other))
	if !sl.StatusLineInstalled(other) {
		t.Error("--claude-home did not install")
	}
	run(uninstall())
	if sl.StatusLineInstalled(own) {
		t.Error("uninstall left the status line")
	}
	if !sl.StatusLineInstalled(other) {
		t.Error("a plain uninstall touched a home that was not named")
	}
	if err := install("--agent", "nobody")(); err == nil {
		t.Error("an unknown agent was accepted")
	}
}
