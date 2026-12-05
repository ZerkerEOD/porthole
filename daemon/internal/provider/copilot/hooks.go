package copilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/hooks"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// The CLI runs every *.json file in <home>/hooks. Ours is a file of its own,
// so installing is writing it and uninstalling is deleting it; nobody else's
// hooks are read or changed.
const hooksFile = "hooks/porthole.json"

// hookEvents are the events the daemon listens to. The payloads do not name
// their event, so each command passes it with --event.
var hookEvents = []string{"sessionStart", "userPromptSubmitted", "agentStop", "sessionEnd", "notification", "permissionRequest"}

// permissionEvent is the one event whose answer the CLI acts on.
const permissionEvent = "permissionRequest"

// hookTimeoutS bounds every hook but the permission request, which may be
// held for an answer from the phone.
const hookTimeoutS = 10

func hooksPath(profileDir string) string {
	return filepath.Join(profileDir, filepath.FromSlash(hooksFile))
}

// shellQuote single-quotes s for sh when it holds more than path characters.
func shellQuote(s string) string {
	plain := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-~", r)) {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// hookCommand is the shell line for one event.
//
// The CLI treats a permissionRequest hook that fails, or prints something
// that is not JSON, as a refusal of the tool call. `porthole hook` itself
// prints {} and exits 0 whenever the daemon cannot answer, but the binary
// can also be gone (uninstalled without removing the hooks), so the line
// falls back to {} on its own: an empty answer leaves the decision to the
// CLI's prompt.
func hookCommand(binary, event string) string {
	return shellQuote(binary) + " hook --provider " + Name + " --event " + event + " 2>/dev/null || printf '{}'"
}

func hooksDoc(binary string, permissionTimeoutS int) []byte {
	hooks := map[string]any{}
	for _, ev := range hookEvents {
		timeout := hookTimeoutS
		if ev == permissionEvent {
			// Above the time the daemon may hold the request. A hook that
			// outlives its timeout is dropped and the CLI asks in the
			// terminal (checked against the CLI).
			timeout = permissionTimeoutS + 10
		}
		hooks[ev] = []any{map[string]any{"type": "command", "bash": hookCommand(binary, ev), "timeoutSec": timeout}}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"version": 1, "hooks": hooks})
	return out.Bytes()
}

// InstallHooks writes <profile>/hooks/porthole.json.
func InstallHooks(profileDir, binary string, permissionTimeoutS int) (changed bool, file string, err error) {
	if permissionTimeoutS <= 0 {
		permissionTimeoutS = 60
	}
	path := hooksPath(profileDir)
	want := hooksDoc(binary, permissionTimeoutS)
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want) {
		return false, path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, path, err
	}
	tmp := path + ".porthole.tmp"
	if err := os.WriteFile(tmp, want, 0o600); err != nil {
		return false, path, err
	}
	return true, path, os.Rename(tmp, path)
}

// UninstallHooks deletes the file InstallHooks wrote, and the hooks folder
// when that leaves it empty.
func UninstallHooks(profileDir string) (changed bool, err error) {
	path := hooksPath(profileDir)
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	_ = os.Remove(filepath.Dir(path)) // fails, as it should, when not empty
	return true, nil
}

// HooksInstalled reports whether the file is there.
func HooksInstalled(profileDir string) bool {
	b, err := os.ReadFile(hooksPath(profileDir))
	return err == nil && bytes.Contains(b, []byte("hook --provider "+Name))
}

// HookBinary returns the program the hooks in the file InstallHooks wrote
// run, "" when the file is not there.
func HookBinary(profileDir string) string {
	b, err := os.ReadFile(hooksPath(profileDir))
	if err != nil {
		return ""
	}
	var doc struct {
		Hooks map[string][]struct {
			Bash string `json:"bash"`
		} `json:"hooks"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return ""
	}
	for _, ev := range hookEvents {
		for _, h := range doc.Hooks[ev] {
			if h.Bash != "" {
				return hooks.Binary(h.Bash)
			}
		}
	}
	return ""
}

// hookPayload is what the CLI writes to a hook command's standard input,
// plus the event name `porthole hook --event` adds.
type hookPayload struct {
	Event            string         `json:"porthole_event"`
	SessionID        string         `json:"sessionId"`
	Cwd              string         `json:"cwd"`
	TranscriptPath   string         `json:"transcriptPath"`
	StopReason       string         `json:"stopReason"`
	Reason           string         `json:"reason"`
	Source           string         `json:"source"`
	NotificationType string         `json:"notification_type"`
	Message          string         `json:"message"`
	ToolName         string         `json:"toolName"`
	ToolInput        map[string]any `json:"toolInput"`
}

// safeID reports whether id can be a folder name under session-state.
func safeID(id string) bool {
	if id == "" || len(id) > 128 || id[0] == '.' {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// DecodeHook maps a hook payload.
func DecodeHook(body []byte) (provider.HookEvent, error) {
	var h hookPayload
	if json.Unmarshal(body, &h) != nil {
		return provider.HookEvent{}, provider.ErrHookPayload
	}
	ev := provider.HookEvent{Name: h.Event, SessionID: h.SessionID, Cwd: h.Cwd}
	if !safeID(h.SessionID) {
		ev.SessionID = ""
		return ev, nil
	}
	// Only the turn end names the event log. For the others it is where the
	// daemon's own home keeps that session, if it has it; a session of
	// another home is known once the scanner has found it running.
	if p := filepath.Clean(h.TranscriptPath); h.TranscriptPath != "" && filepath.IsAbs(p) && filepath.Base(p) == eventsFile && sessionID(p) == h.SessionID {
		ev.TranscriptPath = p
	} else if dir := filepath.Join(DefaultProfileDir(), stateDir, h.SessionID); isDir(dir) {
		ev.TranscriptPath = filepath.Join(dir, eventsFile)
	}
	switch h.Event {
	case "sessionStart":
		ev.Kind, ev.Detail = provider.HookSessionStart, h.Source
	case "userPromptSubmitted":
		ev.Kind = provider.HookPrompt
	case "agentStop":
		ev.Kind, ev.Detail = provider.HookStop, h.StopReason
	case "sessionEnd":
		ev.Kind, ev.Detail = provider.HookSessionEnd, h.Reason
	case "notification":
		ev.Detail = h.NotificationType
		if h.NotificationType == "permission_prompt" {
			ev.Kind, ev.Message = provider.HookWaitingPermission, firstLine(h.Message, 140)
		}
	case permissionEvent:
		ev.Kind, ev.Tool, ev.ToolInput = provider.HookPermissionRequest, h.ToolName, h.ToolInput
	}
	return ev, nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// EncodeDecision renders the answer to a permission request.
func EncodeDecision(_ provider.HookEvent, behavior string) any {
	if behavior == "deny" {
		return map[string]any{"behavior": "deny", "message": "Denied from the Porthole app."}
	}
	return map[string]any{"behavior": behavior}
}
