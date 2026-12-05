package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/hooks"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// hooks.json maps a hook's name to its handlers. Ours is one entry under
// hookName, so installing never touches anyone else's and uninstalling is
// deleting that key.
const hookName = "porthole"

// hookEvents are the events the daemon listens to. They take a flat list of
// handlers; the tool events, which need a matcher, are not used.
var hookEvents = []string{"SessionStart", "PreInvocation", "Stop"}

// hookTimeoutS bounds how long the CLI waits for the hook command. Hooks run
// inside the agent loop, so a daemon that hangs must not hold a turn for
// long; a hook that fails or times out is ignored by the CLI.
const hookTimeoutS = 5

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

func hookEntry(binary string) map[string]any {
	cmd := shellQuote(binary) + " hook --provider " + Name
	entry := map[string]any{}
	for _, ev := range hookEvents {
		entry[ev] = []any{map[string]any{"type": "command", "command": cmd, "timeout": hookTimeoutS}}
	}
	return entry
}

// readHooks loads hooks.json; a missing file is an empty document.
func readHooks(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]any{}, nil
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

func writeHooks(path string, doc map[string]any) error {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".porthole.tmp"
	if err := os.WriteFile(tmp, out.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func sameJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// InstallHooks adds the porthole entry to <profile>/config/hooks.json,
// keeping every other hook.
func InstallHooks(profileDir, binary string) (changed bool, file string, err error) {
	path := hooksPath(profileDir)
	doc, err := readHooks(path)
	if err != nil {
		return false, path, err
	}
	want := hookEntry(binary)
	if sameJSON(doc[hookName], want) {
		return false, path, nil
	}
	doc[hookName] = want
	return true, path, writeHooks(path, doc)
}

// UninstallHooks removes the porthole entry. A file that held nothing else
// is removed with it.
func UninstallHooks(profileDir string) (changed bool, err error) {
	path := hooksPath(profileDir)
	doc, err := readHooks(path)
	if err != nil {
		return false, err
	}
	if _, ok := doc[hookName]; !ok {
		return false, nil
	}
	delete(doc, hookName)
	if len(doc) == 0 {
		return true, os.Remove(path)
	}
	return true, writeHooks(path, doc)
}

// HooksInstalled reports whether hooks.json holds the porthole entry.
func HooksInstalled(profileDir string) bool {
	doc, err := readHooks(hooksPath(profileDir))
	if err != nil {
		return false
	}
	_, ok := doc[hookName].(map[string]any)
	return ok
}

// HookBinary returns the program the porthole entry in hooks.json runs, ""
// when there is none.
func HookBinary(profileDir string) string {
	doc, err := readHooks(hooksPath(profileDir))
	if err != nil {
		return ""
	}
	entry, _ := doc[hookName].(map[string]any)
	for _, ev := range hookEvents {
		list, _ := entry[ev].([]any)
		for _, it := range list {
			m, _ := it.(map[string]any)
			if cmd, _ := m["command"].(string); cmd != "" {
				return hooks.Binary(cmd)
			}
		}
	}
	return ""
}

// hookPayload is what the CLI writes to a hook command's standard input.
type hookPayload struct {
	Event             string   `json:"hookEventName"`
	ConversationID    string   `json:"conversationId"`
	TranscriptPath    string   `json:"transcriptPath"`
	Cwd               string   `json:"cwd"`
	WorkspacePaths    []string `json:"workspacePaths"`
	InvocationNum     *int     `json:"invocationNum"`
	FullyIdle         *bool    `json:"fullyIdle"`
	TerminationReason string   `json:"terminationReason"`
	Error             string   `json:"error"`
}

// DecodeHook maps a hook payload. Every payload names the transcript, so any
// of them can introduce a session: SessionStart only fires for a new
// conversation, not for one that is resumed.
func DecodeHook(body []byte) (provider.HookEvent, error) {
	var h hookPayload
	if json.Unmarshal(body, &h) != nil {
		return provider.HookEvent{}, provider.ErrHookPayload
	}
	// hooks.json is shared with the other Antigravity products (the app and
	// the IDE), which keep their conversations elsewhere. Their events are
	// acknowledged and dropped: only the CLI's sessions are watched.
	if h.TranscriptPath != "" && filepath.Base(dataHome(filepath.Clean(h.TranscriptPath))) != dataDir {
		return provider.HookEvent{Name: h.Event, Detail: "another Antigravity product"}, nil
	}
	ev := provider.HookEvent{Name: h.Event, SessionID: h.ConversationID, Cwd: h.Cwd}
	if ev.Cwd == "" && len(h.WorkspacePaths) > 0 {
		ev.Cwd = h.WorkspacePaths[0]
	}
	// A path is only taken when it is the transcript of the conversation
	// the payload names; the endpoint then checks it lies in a watched home.
	if p := filepath.Clean(h.TranscriptPath); filepath.IsAbs(p) && filepath.Base(p) == transcriptFile && conversationID(p) == h.ConversationID {
		ev.TranscriptPath = p
	}
	switch h.Event {
	case "SessionStart":
		ev.Kind = provider.HookSessionStart
	case "PreInvocation":
		// Fires before every model call. The first of a turn is the prompt;
		// the later ones follow tool results.
		if h.InvocationNum == nil || *h.InvocationNum == 0 {
			ev.Kind = provider.HookPrompt
		}
	case "Stop":
		ev.Detail = h.TerminationReason
		// While background tasks still run the CLI will start another turn
		// on its own when they report.
		if h.FullyIdle == nil || *h.FullyIdle {
			ev.Kind = provider.HookStop
			if h.Error != "" {
				ev.Message = firstLine(h.Error, 140)
			}
		}
	}
	return ev, nil
}
