// Package hooks installs the Claude Code hook entries and the Codex notify
// setting that route events to the daemon, idempotently.
package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ClaudeEvents are the hook events Porthole subscribes to.
var ClaudeEvents = []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop", "Notification", "PermissionRequest", "PermissionDenied", "PostModelSwitch"}

// isOurs recognises a hook command this package wrote: the porthole binary,
// quoted or not, followed by its hook subcommand.
func isOurs(cmd string) bool {
	return strings.HasSuffix(cmd, " hook") && strings.Contains(cmd, "porthole")
}

// shellQuote single-quotes s for a POSIX shell when it holds anything beyond
// plain path characters; a typical install path is left as it is.
func shellQuote(s string) string {
	plain := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-~", r)) {
			plain = false
			break
		}
	}
	if plain && s != "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Binary returns the program a hook command line runs: its first word, with
// the quoting shellQuote adds taken off. It is "" for an empty line.
func Binary(cmd string) string {
	cmd = strings.TrimLeft(cmd, " \t")
	if !strings.HasPrefix(cmd, "'") {
		if i := strings.IndexAny(cmd, " \t"); i >= 0 {
			return cmd[:i]
		}
		return cmd
	}
	// 'a'\''b' is a'b: quoted runs joined by escaped quotes.
	var b strings.Builder
	rest := cmd
	for strings.HasPrefix(rest, "'") {
		end := strings.IndexByte(rest[1:], '\'')
		if end < 0 {
			return ""
		}
		b.WriteString(rest[1 : 1+end])
		rest = rest[end+2:]
		if strings.HasPrefix(rest, `\'`) {
			b.WriteByte('\'')
			rest = rest[2:]
		}
	}
	return b.String()
}

// InstallClaude merges Porthole hook entries into <profile>/settings.json,
// keeping every existing hook. permissionTimeout is seconds the
// PermissionRequest hook may block (Claude's own hook timeout).
func InstallClaude(profileDir, binary string, permissionTimeout int) (changed bool, err error) {
	path := filepath.Join(profileDir, "settings.json")
	var doc map[string]any
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &doc); err != nil {
			return false, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
		doc = map[string]any{}
	default:
		return false, err
	}
	hooks, _ := doc["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	cmd := shellQuote(binary) + " hook"
	for _, ev := range ClaudeEvents {
		timeout := 30
		if ev == "PermissionRequest" {
			timeout = permissionTimeout + 10
		}
		entry := map[string]any{
			"matcher": "",
			"hooks":   []any{map[string]any{"type": "command", "command": cmd, "timeout": timeout}},
		}
		list, _ := hooks[ev].([]any)
		found := false
		for i, it := range list {
			m, _ := it.(map[string]any)
			if m == nil {
				continue
			}
			hs, _ := m["hooks"].([]any)
			for _, h := range hs {
				hm, _ := h.(map[string]any)
				if hm != nil && isOurs(fmt.Sprint(hm["command"])) {
					found = true
					if fmt.Sprint(hm["command"]) != cmd || fmt.Sprint(hm["timeout"]) != fmt.Sprint(timeout) {
						list[i] = entry
						changed = true
					}
				}
			}
		}
		if !found {
			list = append(list, entry)
			changed = true
		}
		hooks[ev] = list
	}
	doc["hooks"] = hooks
	if !changed {
		return false, nil
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return false, err
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return false, err
	}
	tmp := path + ".porthole.tmp"
	if err := os.WriteFile(tmp, out.Bytes(), 0o600); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

// UninstallClaude removes Porthole entries from settings.json.
func UninstallClaude(profileDir string) (changed bool, err error) {
	path := filepath.Join(profileDir, "settings.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return false, err
	}
	hooks, _ := doc["hooks"].(map[string]any)
	for ev, v := range hooks {
		list, _ := v.([]any)
		var keep []any
		for _, it := range list {
			m, _ := it.(map[string]any)
			hs, _ := m["hooks"].([]any)
			ours := false
			for _, h := range hs {
				hm, _ := h.(map[string]any)
				if hm != nil && isOurs(fmt.Sprint(hm["command"])) {
					ours = true
				}
			}
			if ours {
				changed = true
				continue
			}
			keep = append(keep, it)
		}
		if len(keep) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = keep
		}
	}
	if !changed {
		return false, nil
	}
	if len(hooks) == 0 {
		// Nothing of the user's own is left there: leave no empty section.
		delete(doc, "hooks")
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(path, append(out, '\n'), 0o600)
}

// InstallCodex sets `notify` in <profile>/config.toml when absent. If notify
// is already set to something else it returns ErrNotifyTaken with the line
// the user should merge by hand.
func InstallCodex(profileDir, binary string) (changed bool, err error) {
	path := filepath.Join(profileDir, "config.toml")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	want := fmt.Sprintf("notify = [%q, %q]", binary, "codex-notify")
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "notify") && strings.Contains(t, "=") {
			if !strings.Contains(t, "codex-notify") {
				return false, fmt.Errorf("%w: config.toml already has %q; replace it with %s", ErrNotifyTaken, t, want)
			}
			// Ours. A line this package wrote for a binary at another path
			// is pointed at this one; one edited into another shape is the
			// user's and stays.
			if _, plain := codexNotifyBinary(t); !plain || t == want {
				return false, nil
			}
			lines[i] = want
			return true, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600)
		}
	}
	// Top-level keys must precede any [table]; insert at the top.
	content := want + "\n" + string(b)
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(content), 0o600)
}

// ErrNotifyTaken means Codex already has a notify program configured.
var ErrNotifyTaken = errors.New("codex notify already configured")

// ClaudeInstalled reports whether <profile>/settings.json holds a Porthole
// hook entry.
func ClaudeInstalled(profileDir string) bool {
	b, err := os.ReadFile(filepath.Join(profileDir, "settings.json"))
	if err != nil {
		return false
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return false
	}
	for _, list := range doc.Hooks {
		for _, entry := range list {
			for _, h := range entry.Hooks {
				if isOurs(h.Command) {
					return true
				}
			}
		}
	}
	return false
}

// ClaudeBinary returns the program the Porthole hook entries in
// <profile>/settings.json run, "" when there are none.
func ClaudeBinary(profileDir string) string {
	b, err := os.ReadFile(filepath.Join(profileDir, "settings.json"))
	if err != nil {
		return ""
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return ""
	}
	// Every entry is written with one binary; should they differ, report one
	// that is missing rather than one that is there.
	found := ""
	for _, list := range doc.Hooks {
		for _, entry := range list {
			for _, h := range entry.Hooks {
				if !isOurs(h.Command) {
					continue
				}
				bin := Binary(h.Command)
				if _, err := os.Stat(bin); err != nil {
					return bin
				}
				found = bin
			}
		}
	}
	return found
}

// CodexBinary returns the program the notify line InstallCodex wrote runs,
// "" when there is none or the line has been edited into another shape.
func CodexBinary(profileDir string) string {
	b, err := os.ReadFile(filepath.Join(profileDir, "config.toml"))
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if isCodexNotify(l) {
			bin, _ := codexNotifyBinary(l)
			return bin
		}
	}
	return ""
}

// codexNotifyBinary reads the binary out of a notify line of exactly the
// shape InstallCodex writes: notify = ["<binary>", "codex-notify"].
func codexNotifyBinary(line string) (bin string, ok bool) {
	t := strings.TrimSpace(line)
	rest, found := strings.CutPrefix(t, "notify = [")
	if !found {
		return "", false
	}
	q, err := strconv.QuotedPrefix(rest)
	if err != nil || rest[len(q):] != `, "codex-notify"]` {
		return "", false
	}
	bin, err = strconv.Unquote(q)
	return bin, err == nil
}

// isCodexNotify recognises the notify line InstallCodex writes.
func isCodexNotify(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "notify") && strings.Contains(t, "=") && strings.Contains(t, "codex-notify")
}

// CodexInstalled reports whether <profile>/config.toml routes notify to
// Porthole.
func CodexInstalled(profileDir string) bool {
	b, err := os.ReadFile(filepath.Join(profileDir, "config.toml"))
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if isCodexNotify(l) {
			return true
		}
	}
	return false
}

// UninstallCodex removes the notify line InstallCodex wrote from
// <profile>/config.toml. A notify line that runs something else is kept.
func UninstallCodex(profileDir string) (changed bool, err error) {
	path := filepath.Join(profileDir, "config.toml")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(b), "\n")
	keep := lines[:0:0]
	for _, l := range lines {
		if isCodexNotify(l) {
			changed = true
			continue
		}
		keep = append(keep, l)
	}
	if !changed {
		return false, nil
	}
	return true, os.WriteFile(path, []byte(strings.Join(keep, "\n")), 0o600)
}
