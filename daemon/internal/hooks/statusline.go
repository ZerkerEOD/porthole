package hooks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Claude Code runs one status line command and hands it, on stdin, figures
// it gives no other program: among them how much of the plan's five-hour
// and weekly allowance is used. Porthole's command forwards those to the
// daemon. A status line the person already has keeps working: Porthole's
// command runs it and prints what it prints.

// statusLineArgs follow the binary in the command Porthole installs.
const statusLineArgs = " statusline --provider claude"

// isOurStatusLine recognises a status line command this package wrote: by
// the arguments it writes after the binary, whatever the binary is called
// and wherever it is. A command of the person's own that merely has both
// words in it is theirs.
func isOurStatusLine(cmd string) bool {
	_, rest, ok := strings.Cut(cmd, statusLineArgs)
	return ok && (rest == "" || strings.HasPrefix(rest, " --wrap "))
}

// statusLineCommand is the command for binary that also runs wrapped, the
// person's own status line command, when there is one.
func statusLineCommand(binary, wrapped string) string {
	cmd := shellQuote(binary) + statusLineArgs
	if wrapped != "" {
		cmd += " --wrap " + shellQuoteAlways(wrapped)
	}
	return cmd
}

// shellQuoteAlways single-quotes s for a POSIX shell.
func shellQuoteAlways(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// wrappedCommand returns the person's own command inside one of ours: the
// value of --wrap, unquoted. It is "" when there is none.
func wrappedCommand(cmd string) string {
	_, rest, ok := strings.Cut(cmd, " --wrap ")
	if !ok {
		return ""
	}
	rest = strings.TrimSpace(rest)
	var b strings.Builder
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

// settingsFile is the settings.json of a home: the file itself when the one
// in the home is a link to it, so that a write goes where the link points
// and does not replace the link.
func settingsFile(profileDir string) string {
	path := filepath.Join(profileDir, "settings.json")
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// ClaudeSettings reads the settings.json of a Claude Code home; a home
// without one has none.
func ClaudeSettings(profileDir string) (map[string]any, error) {
	return readSettings(settingsFile(profileDir))
}

func readSettings(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return map[string]any{}, nil
	case err != nil:
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

func writeSettings(path string, doc map[string]any) error {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".porthole.tmp"
	if err := os.WriteFile(tmp, out.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// statusLineRecord is what the home's settings said before Porthole's
// command went in, kept under the daemon's state so that taking it out
// again puts back exactly that.
type statusLineRecord struct {
	Settings string `json:"settings"`
	// Previous is the statusLine value as it was; absent when there was none.
	Previous json.RawMessage `json:"previous,omitempty"`
}

func recordPath(stateDir, settings string) string {
	sum := sha256.Sum256([]byte(settings))
	return filepath.Join(stateDir, "statusline", hex.EncodeToString(sum[:8])+".json")
}

// InstallClaudeStatusLine makes Porthole's command the status line of the
// home, around the one that is there when there is one. It reports whether
// the settings changed.
func InstallClaudeStatusLine(profileDir, binary, stateDir string) (changed bool, file string, err error) {
	path := settingsFile(profileDir)
	doc, err := readSettings(path)
	if err != nil {
		return false, path, err
	}
	cur, had := doc["statusLine"].(map[string]any)
	curCmd := ""
	if had {
		curCmd, _ = cur["command"].(string)
	}
	var next map[string]any
	switch {
	case had && isOurStatusLine(curCmd):
		// Ours already: point it at this binary and keep what it wraps.
		want := statusLineCommand(binary, wrappedCommand(curCmd))
		if curCmd == want {
			return false, path, nil
		}
		next = cur
		next["command"] = want
	case had && curCmd != "":
		// The person's own. Remember it as it is, and run it from ours.
		prev, _ := json.Marshal(cur)
		if err := saveStatusLineRecord(stateDir, path, prev); err != nil {
			return false, path, err
		}
		next = map[string]any{}
		for k, v := range cur {
			next[k] = v
		}
		next["type"], next["command"] = "command", statusLineCommand(binary, curCmd)
	default:
		if err := saveStatusLineRecord(stateDir, path, nil); err != nil {
			return false, path, err
		}
		next = map[string]any{"type": "command", "command": statusLineCommand(binary, "")}
	}
	doc["statusLine"] = next
	return true, path, writeSettings(path, doc)
}

func saveStatusLineRecord(stateDir, settings string, previous json.RawMessage) error {
	if stateDir == "" {
		return nil
	}
	p := recordPath(stateDir, settings)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(statusLineRecord{Settings: settings, Previous: previous}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(b, '\n'), 0o600)
}

// UninstallClaudeStatusLine takes Porthole's command out of the home's
// settings and puts back what was there before. A status line that is not
// Porthole's is left as it is.
func UninstallClaudeStatusLine(profileDir, stateDir string) (changed bool, err error) {
	path := settingsFile(profileDir)
	doc, err := readSettings(path)
	if err != nil {
		return false, err
	}
	cur, _ := doc["statusLine"].(map[string]any)
	curCmd, _ := cur["command"].(string)
	if cur == nil || !isOurStatusLine(curCmd) {
		return false, nil
	}
	restored := false
	if stateDir != "" {
		rp := recordPath(stateDir, path)
		if b, rerr := os.ReadFile(rp); rerr == nil {
			var rec statusLineRecord
			if json.Unmarshal(b, &rec) == nil && rec.Settings == path {
				var prev map[string]any
				if len(rec.Previous) > 0 && json.Unmarshal(rec.Previous, &prev) == nil && prev != nil {
					doc["statusLine"] = prev
				} else {
					delete(doc, "statusLine")
				}
				restored = true
			}
			_ = os.Remove(rp)
		}
	}
	if !restored {
		// No record (another machine's state, or it was cleared): what our
		// command wraps is the person's.
		if w := wrappedCommand(curCmd); w != "" {
			cur["command"] = w
			doc["statusLine"] = cur
		} else {
			delete(doc, "statusLine")
		}
	}
	return true, writeSettings(path, doc)
}

// ClaudeStatusLineInstalled reports whether the home's status line is
// Porthole's command.
func ClaudeStatusLineInstalled(profileDir string) bool {
	doc, err := readSettings(settingsFile(profileDir))
	if err != nil {
		return false
	}
	cur, _ := doc["statusLine"].(map[string]any)
	cmd, _ := cur["command"].(string)
	return isOurStatusLine(cmd)
}

// ClaudeStatusLineBinary returns the program the home's status line runs
// when it is Porthole's, "" otherwise.
func ClaudeStatusLineBinary(profileDir string) string {
	doc, err := readSettings(settingsFile(profileDir))
	if err != nil {
		return ""
	}
	cur, _ := doc["statusLine"].(map[string]any)
	cmd, _ := cur["command"].(string)
	if !isOurStatusLine(cmd) {
		return ""
	}
	return Binary(cmd)
}
