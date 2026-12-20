package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func settingsOf(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func statusLineOf(t *testing.T, home string) (cmd string, obj map[string]any) {
	t.Helper()
	obj, _ = settingsOf(t, filepath.Join(home, "settings.json"))["statusLine"].(map[string]any)
	cmd, _ = obj["command"].(string)
	return cmd, obj
}

func TestStatusLineIntoAHomeWithoutOne(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"model":"opus","hooks":{"Stop":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, file, err := InstallClaudeStatusLine(home, "/usr/local/bin/porthole", state)
	if err != nil || !changed || file != filepath.Join(home, "settings.json") {
		t.Fatalf("install: %v %v %s", changed, err, file)
	}
	cmd, obj := statusLineOf(t, home)
	if cmd != "/usr/local/bin/porthole statusline --provider claude" || obj["type"] != "command" {
		t.Errorf("statusLine = %v", obj)
	}
	if doc := settingsOf(t, file); doc["model"] != "opus" || doc["hooks"] == nil {
		t.Errorf("the other settings were touched: %v", doc)
	}
	if !ClaudeStatusLineInstalled(home) || ClaudeStatusLineBinary(home) != "/usr/local/bin/porthole" {
		t.Error("not reported as installed")
	}
	// Again changes nothing; another binary is a change.
	if changed, _, _ := InstallClaudeStatusLine(home, "/usr/local/bin/porthole", state); changed {
		t.Error("a second install changed the file")
	}
	if changed, _, _ := InstallClaudeStatusLine(home, "/opt/my tools/porthole", state); !changed {
		t.Error("a moved binary was not written")
	}
	if cmd, _ := statusLineOf(t, home); cmd != "'/opt/my tools/porthole' statusline --provider claude" {
		t.Errorf("command = %q", cmd)
	}
	// Taking it out leaves no status line, as before.
	if changed, err := UninstallClaudeStatusLine(home, state); err != nil || !changed {
		t.Fatalf("uninstall: %v %v", changed, err)
	}
	if doc := settingsOf(t, file); doc["statusLine"] != nil || doc["model"] != "opus" {
		t.Errorf("after uninstall: %v", doc)
	}
	if ClaudeStatusLineInstalled(home) {
		t.Error("still reported as installed")
	}
	if changed, _ := UninstallClaudeStatusLine(home, state); changed {
		t.Error("a second uninstall changed the file")
	}
}

func TestStatusLineAroundThePersonsOwn(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	const own = `~/.claude/statusline.sh --style 'two words'`
	before := `{"statusLine":{"type":"command","command":` + string(mustJSON(own)) + `,"padding":2,"refreshInterval":30}}`
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InstallClaudeStatusLine(home, "/bin/porthole", state); err != nil {
		t.Fatal(err)
	}
	cmd, obj := statusLineOf(t, home)
	if !strings.HasPrefix(cmd, "/bin/porthole statusline --provider claude --wrap '") || wrappedCommand(cmd) != own {
		t.Fatalf("command = %q (wraps %q)", cmd, wrappedCommand(cmd))
	}
	// What the person set beside the command stays.
	if obj["padding"] != float64(2) || obj["refreshInterval"] != float64(30) {
		t.Errorf("statusLine = %v", obj)
	}
	// A refresh for a moved binary keeps what is wrapped, and the record of
	// the person's own.
	if _, _, err := InstallClaudeStatusLine(home, "/opt/porthole", state); err != nil {
		t.Fatal(err)
	}
	if cmd, _ := statusLineOf(t, home); wrappedCommand(cmd) != own || !strings.HasPrefix(cmd, "/opt/porthole ") {
		t.Errorf("after a refresh: %q", cmd)
	}
	if _, err := UninstallClaudeStatusLine(home, state); err != nil {
		t.Fatal(err)
	}
	cmd, obj = statusLineOf(t, home)
	if cmd != own || obj["padding"] != float64(2) || obj["refreshInterval"] != float64(30) || obj["type"] != "command" {
		t.Errorf("restored statusLine = %v", obj)
	}

	// Without the record (the state directory was cleared) the wrapped
	// command is still put back.
	if _, _, err := InstallClaudeStatusLine(home, "/bin/porthole", state); err != nil {
		t.Fatal(err)
	}
	if _, err := UninstallClaudeStatusLine(home, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if cmd, _ := statusLineOf(t, home); cmd != own {
		t.Errorf("restored without a record: %q", cmd)
	}
}

func TestStatusLineLeavesAnothersAlone(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	before := `{"statusLine":{"type":"command","command":"mine.sh"}}`
	path := filepath.Join(home, "settings.json")
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := UninstallClaudeStatusLine(home, state); err != nil || changed {
		t.Errorf("uninstall touched a status line that is not ours: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(path); string(b) != before {
		t.Errorf("file = %s", b)
	}
	if ClaudeStatusLineInstalled(home) || ClaudeStatusLineInstalled(t.TempDir()) {
		t.Error("reported as installed")
	}
	// Settings that do not parse are an error and are not replaced.
	if err := os.WriteFile(path, []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InstallClaudeStatusLine(home, "/bin/porthole", state); err == nil {
		t.Error("broken settings were written over")
	}
	if b, _ := os.ReadFile(path); string(b) != `{not json` {
		t.Errorf("file = %s", b)
	}
}

// A home whose settings.json links to a shared file is written through the
// link: the link stays, and the shared file gets the change.
func TestStatusLineThroughALinkedSettingsFile(t *testing.T) {
	home, shared, state := t.TempDir(), t.TempDir(), t.TempDir()
	real := filepath.Join(shared, "settings.json")
	if err := os.WriteFile(real, []byte(`{"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "settings.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, file, err := InstallClaudeStatusLine(home, "/bin/porthole", state); err != nil || file != mustReal(t, real) {
		t.Fatalf("install: %v %s", err, file)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if doc := settingsOf(t, real); doc["statusLine"] == nil || doc["model"] != "opus" {
		t.Errorf("shared file = %v", doc)
	}
	if _, err := UninstallClaudeStatusLine(home, state); err != nil {
		t.Fatal(err)
	}
	if doc := settingsOf(t, real); doc["statusLine"] != nil {
		t.Errorf("after uninstall: %v", doc)
	}
}

func TestWrappedCommand(t *testing.T) {
	for _, own := range []string{"a.sh", "a.sh --x 'y z'", `echo "it's"`, "'quoted' at both 'ends'", "~/bin/s $HOME"} {
		cmd := statusLineCommand("/bin/porthole", own)
		if got := wrappedCommand(cmd); got != own {
			t.Errorf("%q came back as %q (command %q)", own, got, cmd)
		}
	}
	if wrappedCommand("/bin/porthole statusline --provider claude") != "" {
		t.Error("a command that wraps nothing")
	}
}

func mustJSON(s string) []byte {
	b, _ := json.Marshal(s)
	return b
}

func mustReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Porthole's command is known by what it writes after the binary, not by
// the binary's name.
func TestIsOurStatusLine(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/usr/local/bin/porthole statusline --provider claude":               true,
		"'/opt/my tools/ph' statusline --provider claude":                    true,
		"/home/dev/bin/ph statusline --provider claude --wrap 'mine.sh --x'": true,
		statusLineCommand("/home/dev/bin/ph", "it's mine.sh"):                true,
		"~/dotfiles/porthole/bar statusline":                                 false,
		"porthole-prompt statusline --theme dark":                            false,
		"/usr/local/bin/porthole statusline --provider claudette":            false,
		"mine.sh": false,
		"":        false,
	} {
		if got := isOurStatusLine(cmd); got != want {
			t.Errorf("isOurStatusLine(%q) = %v", cmd, got)
		}
	}
}

// A binary that is not called porthole is wrapped once, however often it is
// installed, and is taken out again.
func TestStatusLineOfARenamedBinary(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "settings.json")
	if err := os.WriteFile(path, []byte(`{"statusLine":{"type":"command","command":"mine.sh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, _, err := InstallClaudeStatusLine(home, "/home/dev/bin/ph", state); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	if n := strings.Count(string(b), "--wrap"); n != 1 {
		t.Fatalf("wrapped %d times: %s", n, b)
	}
	if !ClaudeStatusLineInstalled(home) {
		t.Error("not reported as installed")
	}
	if changed, err := UninstallClaudeStatusLine(home, state); err != nil || !changed {
		t.Fatalf("uninstall: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"mine.sh"`) || strings.Contains(string(b), "statusline --provider") {
		t.Errorf("after uninstall: %s", b)
	}
}

// A command of the person's own with both words in it is theirs: it is
// wrapped, not taken for Porthole's and replaced.
func TestStatusLineKeepsALookalike(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "settings.json")
	const own = "~/dotfiles/porthole/bar statusline"
	if err := os.WriteFile(path, []byte(`{"statusLine":{"type":"command","command":"`+own+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := UninstallClaudeStatusLine(home, state); err != nil || changed {
		t.Fatalf("uninstall touched it: %v %v", changed, err)
	}
	if _, _, err := InstallClaudeStatusLine(home, "/usr/local/bin/porthole", state); err != nil {
		t.Fatal(err)
	}
	var s struct {
		StatusLine struct{ Command string } `json:"statusLine"`
	}
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if got := wrappedCommand(s.StatusLine.Command); got != own {
		t.Fatalf("wrapped %q in %q", got, s.StatusLine.Command)
	}
	if _, err := UninstallClaudeStatusLine(home, state); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), own) {
		t.Errorf("after uninstall: %s", b)
	}
}
