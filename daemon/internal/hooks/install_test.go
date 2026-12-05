package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallClaudePreservesExisting(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":"x","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"python3 guard.py"}]}],"Stop":[{"matcher":"","hooks":[{"type":"command","command":"say done"}]}]}}`), 0o600)
	ch, err := InstallClaude(dir, "/usr/bin/porthole", 60)
	if err != nil || !ch {
		t.Fatalf("install: %v %v", ch, err)
	}
	ch, err = InstallClaude(dir, "/usr/bin/porthole", 60)
	if err != nil || ch {
		t.Fatalf("second install should be a no-op: %v %v", ch, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	var doc map[string]any
	json.Unmarshal(b, &doc)
	if doc["model"] != "x" {
		t.Fatal("other settings lost")
	}
	hooks := doc["hooks"].(map[string]any)
	if len(hooks["PreToolUse"].([]any)) != 1 {
		t.Fatal("existing PreToolUse hook lost")
	}
	if len(hooks["Stop"].([]any)) != 2 {
		t.Fatalf("Stop should have user hook + ours: %v", hooks["Stop"])
	}
	pr := hooks["PermissionRequest"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if pr["timeout"].(float64) != 70 {
		t.Fatalf("permission timeout: %v", pr["timeout"])
	}
	ch, err = UninstallClaude(dir)
	if err != nil || !ch {
		t.Fatal("uninstall")
	}
	b, _ = os.ReadFile(filepath.Join(dir, "settings.json"))
	if strings.Contains(string(b), "porthole hook") {
		t.Fatal("hooks not removed")
	}
	json.Unmarshal(b, &doc)
	if len(doc["hooks"].(map[string]any)["Stop"].([]any)) != 1 {
		t.Fatal("user Stop hook lost on uninstall")
	}
}

func TestInstallCodex(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model = \"gpt-5.5\"\n[mcp_servers.x]\nurl = \"y\"\n"), 0o600)
	ch, err := InstallCodex(dir, "/usr/bin/porthole")
	if err != nil || !ch {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "config.toml"))
	if !strings.HasPrefix(string(b), "notify = [\"/usr/bin/porthole\", \"codex-notify\"]\n") {
		t.Fatalf("got %q", b)
	}
	if ch, _ := InstallCodex(dir, "/usr/bin/porthole"); ch {
		t.Fatal("should be idempotent")
	}
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("notify = [\"other\"]\n"), 0o600)
	if _, err := InstallCodex(dir, "/usr/bin/porthole"); err == nil {
		t.Fatal("expected conflict error")
	}
}

func TestShellQuote(t *testing.T) {
	if q := shellQuote("/home/u/.local/bin/porthole"); q != "/home/u/.local/bin/porthole" {
		t.Fatalf("plain path changed: %q", q)
	}
	q := shellQuote("/Users/a b/it's/porthole")
	if q != `'/Users/a b/it'\''s/porthole'` {
		t.Fatalf("quoted: %q", q)
	}
	if !isOurs(q+" hook") || !isOurs("/usr/bin/porthole hook") || isOurs("/usr/bin/other hook") {
		t.Fatal("isOurs")
	}
}

func TestClaudeInstalled(t *testing.T) {
	dir := t.TempDir()
	if ClaudeInstalled(dir) {
		t.Fatal("installed with no settings.json")
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"hooks":{"Stop":[{"matcher":"","hooks":[{"type":"command","command":"other-tool hook"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ClaudeInstalled(dir) {
		t.Fatal("another tool's hook counted as ours")
	}
	// A binary path that needs quoting is still recognised.
	if _, err := InstallClaude(dir, "/opt/my tools/porthole", 60); err != nil {
		t.Fatal(err)
	}
	if !ClaudeInstalled(dir) {
		t.Fatal("not installed after InstallClaude")
	}
	if _, err := UninstallClaude(dir); err != nil {
		t.Fatal(err)
	}
	if ClaudeInstalled(dir) {
		t.Fatal("still installed after UninstallClaude")
	}
}

func TestUninstallCodex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if ch, err := UninstallCodex(dir); err != nil || ch {
		t.Fatalf("no config.toml: changed=%v err=%v", ch, err)
	}
	const before = "model = \"gpt-5\"\n\n[tui]\nnotifications = true\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if CodexInstalled(dir) {
		t.Fatal("installed before InstallCodex")
	}
	if ch, err := InstallCodex(dir, "/usr/local/bin/porthole"); err != nil || !ch {
		t.Fatalf("install: changed=%v err=%v", ch, err)
	}
	if !CodexInstalled(dir) {
		t.Fatal("not installed after InstallCodex")
	}
	if ch, err := UninstallCodex(dir); err != nil || !ch {
		t.Fatalf("uninstall: changed=%v err=%v", ch, err)
	}
	if b, _ := os.ReadFile(path); string(b) != before {
		t.Fatalf("config.toml after install+uninstall:\n%q\nwant\n%q", b, before)
	}
	if ch, err := UninstallCodex(dir); err != nil || ch {
		t.Fatalf("second uninstall: changed=%v err=%v", ch, err)
	}

	// Someone else's notify program is left alone.
	const theirs = "notify = [\"terminal-notifier\", \"-message\"]\nmodel = \"gpt-5\"\n"
	if err := os.WriteFile(path, []byte(theirs), 0o600); err != nil {
		t.Fatal(err)
	}
	if CodexInstalled(dir) {
		t.Fatal("another notify program counted as ours")
	}
	if ch, err := UninstallCodex(dir); err != nil || ch {
		t.Fatalf("foreign notify: changed=%v err=%v", ch, err)
	}
	if b, _ := os.ReadFile(path); string(b) != theirs {
		t.Fatalf("foreign notify line was changed: %q", b)
	}
}

// A notify line written for a binary at another path is pointed at the new
// one; a line the user reshaped is left alone.
func TestInstallCodexRepairsItsOwnLine(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte("notify = [\"/tmp/build/porthole\", \"codex-notify\"]\nmodel = \"x\"\n"), 0o600)
	if got := CodexBinary(dir); got != "/tmp/build/porthole" {
		t.Fatalf("CodexBinary = %q", got)
	}
	ch, err := InstallCodex(dir, "/home/u/.local/bin/porthole")
	if err != nil || !ch {
		t.Fatalf("changed=%v err=%v", ch, err)
	}
	b, _ := os.ReadFile(cfg)
	if string(b) != "notify = [\"/home/u/.local/bin/porthole\", \"codex-notify\"]\nmodel = \"x\"\n" {
		t.Fatalf("got %q", b)
	}
	if got := CodexBinary(dir); got != "/home/u/.local/bin/porthole" {
		t.Fatalf("CodexBinary after the repair = %q", got)
	}
	own := "notify = [\"sh\", \"-c\", \"porthole codex-notify; beep\"]\n"
	os.WriteFile(cfg, []byte(own), 0o600)
	if ch, err := InstallCodex(dir, "/home/u/.local/bin/porthole"); err != nil || ch {
		t.Fatalf("a reshaped line: changed=%v err=%v", ch, err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != own {
		t.Fatalf("a reshaped line was rewritten: %q", b)
	}
	if got := CodexBinary(dir); got != "" {
		t.Fatalf("CodexBinary of a reshaped line = %q", got)
	}
}

// Binary undoes shellQuote and stops at the first word.
func TestBinary(t *testing.T) {
	for _, bin := range []string{"/usr/local/bin/porthole", "/home/a b/porthole", "/home/it's/porthole", "porthole"} {
		if got := Binary(shellQuote(bin) + " hook --provider x 2>/dev/null || printf '{}'"); got != bin {
			t.Errorf("Binary of the line for %q = %q", bin, got)
		}
	}
	if got := Binary(""); got != "" {
		t.Errorf("Binary of nothing = %q", got)
	}
}

// ClaudeBinary names the program the installed entries run, and prefers one
// that is missing when entries disagree.
func TestClaudeBinary(t *testing.T) {
	dir := t.TempDir()
	if got := ClaudeBinary(dir); got != "" {
		t.Fatalf("no settings: %q", got)
	}
	gone := filepath.Join(dir, "gone", "porthole")
	if _, err := InstallClaude(dir, gone, 60); err != nil {
		t.Fatal(err)
	}
	if got := ClaudeBinary(dir); got != gone {
		t.Fatalf("got %q, want %q", got, gone)
	}
	here := filepath.Join(dir, "porthole")
	os.WriteFile(here, nil, 0o755)
	if _, err := InstallClaude(dir, here, 60); err != nil {
		t.Fatal(err)
	}
	if got := ClaudeBinary(dir); got != here {
		t.Fatalf("after a reinstall: %q, want %q", got, here)
	}
}

// Removing the hooks from settings that had none of their own leaves no
// empty hooks section behind.
func TestUninstallClaudeLeavesNoEmptySection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	os.WriteFile(path, []byte(`{"model":"x"}`), 0o600)
	if _, err := InstallClaude(dir, "/usr/bin/porthole", 60); err != nil {
		t.Fatal(err)
	}
	if ch, err := UninstallClaude(dir); err != nil || !ch {
		t.Fatalf("changed=%v err=%v", ch, err)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "hooks") || !strings.Contains(string(b), `"model": "x"`) {
		t.Fatalf("got %s", b)
	}
}
