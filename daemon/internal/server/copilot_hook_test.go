package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

const (
	copilotID  = "114291b7-c6be-4be6-b65f-7824bd2aa4a0"
	copilotKey = "copilot:" + copilotID
)

// copilotEnv puts one Copilot session in the test home and returns a
// function that posts a hook payload the way `porthole hook --event` does.
func copilotEnv(t *testing.T, tune func(*config.Config)) (*hookEnv, func(event string, extra map[string]any) string) {
	t.Helper()
	e := newHookEnv(t, tune)
	t.Setenv("COPILOT_HOME", "")
	dir := filepath.Join(os.Getenv("HOME"), ".copilot", "session-state", copilotID)
	fixtures := filepath.Join("..", "provider", "copilot", "testdata")
	for _, name := range []string{"events.jsonl", "workspace.yaml"} {
		b, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return e, func(event string, extra map[string]any) string {
		m := map[string]any{"sessionId": copilotID, "timestamp": 1795895190435, "cwd": "/home/me/proj", "porthole_event": event}
		for k, v := range extra {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
}

func TestCopilotHooksTurn(t *testing.T) {
	e, payload := copilotEnv(t, nil)
	post := func(body string) {
		t.Helper()
		if code, out := e.post("/hook/copilot", body); code != 200 || len(out) != 0 {
			t.Fatalf("code %d reply %v, want 200 {}", code, out)
		}
	}
	// The prompt payload names no event log; the session is found in the
	// daemon's own home.
	post(payload("userPromptSubmitted", map[string]any{"prompt": "go"}))
	s, ok := e.reg.Get(copilotKey)
	if !ok || s.Provider != "copilot" || s.Status != transcript.StatusBusy || s.Cwd != "/home/me/proj" || s.Branch != "main" || !strings.HasPrefix(s.Title, "Append a new line") {
		t.Fatalf("session = %+v (found %v)", s, ok)
	}
	// Nobody is watching: the request is not held, and the CLI's own prompt
	// is announced by its notification.
	start := time.Now()
	post(payload("permissionRequest", map[string]any{"hookName": "permissionRequest", "toolName": "bash", "toolInput": map[string]any{"command": "touch a.txt"}}))
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("held for %s with nobody watching", d)
	}
	post(payload("notification", map[string]any{"notification_type": "permission_prompt", "message": "Run command: touch a.txt", "title": "Permission needed"}))
	if s, _ := e.reg.Get(copilotKey); s.Status != transcript.StatusWaitingPermission {
		t.Fatalf("status at the prompt = %s", s.Status)
	}
	post(payload("agentStop", map[string]any{"stopReason": "end_turn"}))
	if s, _ := e.reg.Get(copilotKey); s.Status != transcript.StatusIdle {
		t.Fatalf("status after the turn = %s", s.Status)
	}
	post(payload("sessionEnd", map[string]any{"reason": "complete"}))
	if s, _ := e.reg.Get(copilotKey); s.Status != transcript.StatusExited {
		t.Fatalf("status after the CLI left = %s", s.Status)
	}
	// A session the home does not have, and one whose id is a path.
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "../../etc"} {
		b, _ := json.Marshal(map[string]any{"sessionId": id, "porthole_event": "userPromptSubmitted"})
		post(string(b))
	}
	if n := len(e.reg.Sessions()); n != 1 {
		t.Fatalf("%d sessions, want the one", n)
	}
	if code, _ := e.post("/hook/copilot", `{"sessionId":`); code != 400 {
		t.Fatalf("malformed body: code %d", code)
	}
}

// A phone has the session open: the request is held, and the answer goes
// back in the form the CLI acts on.
func TestCopilotHookPermissionHeld(t *testing.T) {
	for behavior, want := range map[string]map[string]any{
		"allow": {"behavior": "allow"},
		"deny":  {"behavior": "deny", "message": "Denied from the Porthole app."},
	} {
		e, payload := copilotEnv(t, nil)
		e.post("/hook/copilot", payload("userPromptSubmitted", map[string]any{"prompt": "go"}))
		if _, _, err := e.reg.Subscribe(copilotKey, 0, 10); err != nil {
			t.Fatal(err)
		}
		type reply struct {
			code int
			out  map[string]any
		}
		done := make(chan reply, 1)
		go func() {
			code, out := e.post("/hook/copilot", payload("permissionRequest", map[string]any{"hookName": "permissionRequest", "toolName": "bash", "toolInput": map[string]any{"command": "rm -rf build"}}))
			done <- reply{code, out}
		}()
		var pending []core.PermissionRequest
		deadline := time.Now().Add(3 * time.Second)
		for len(pending) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			pending = e.reg.Permissions().Pending()
		}
		if len(pending) != 1 || pending[0].SessionKey != copilotKey || pending[0].ToolName != "bash" || pending[0].ToolInput["command"] != "rm -rf build" {
			t.Fatalf("pending = %+v", pending)
		}
		if err := e.reg.Permissions().Answer(pending[0].ID, behavior); err != nil {
			t.Fatal(err)
		}
		r := <-done
		if r.code != 200 || !reflect.DeepEqual(r.out, want) {
			t.Fatalf("%s: code %d reply %v, want %v", behavior, r.code, r.out, want)
		}
	}
}

// Nobody answers in time: the reply is empty, which leaves the decision to
// the CLI's own prompt. It must never be a decision.
func TestCopilotHookPermissionTimesOut(t *testing.T) {
	e, payload := copilotEnv(t, func(c *config.Config) { c.Hooks.PermissionTimeoutS = 1 })
	e.post("/hook/copilot", payload("userPromptSubmitted", map[string]any{"prompt": "go"}))
	if _, _, err := e.reg.Subscribe(copilotKey, 0, 10); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	code, out := e.post("/hook/copilot", payload("permissionRequest", map[string]any{"hookName": "permissionRequest", "toolName": "bash", "toolInput": map[string]any{"command": "ls"}}))
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Fatalf("returned after %s, want about 1s", d)
	}
	if code != 200 || len(out) != 0 {
		t.Fatalf("code %d reply %v, want an empty reply", code, out)
	}
}
