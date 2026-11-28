package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// The Antigravity CLI's hooks through the shared endpoint: a resumed
// conversation is first heard of at its prompt, a turn that leaves a
// background task running is not over, and the turn end is announced once.
func TestAntigravityHooks(t *testing.T) {
	e := newHookEnv(t, nil)
	const id = "4b013d62-f351-454f-b0f8-fd99ce328d3e"
	const key = "antigravity:" + id
	home := os.Getenv("HOME")
	data := filepath.Join(home, ".gemini", "antigravity-cli")
	path := filepath.Join(data, "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	fixtures := filepath.Join("..", "provider", "antigravity", "testdata")
	for src, dst := range map[string]string{"transcript_full.jsonl": path, "jetbox_summaries_proto.pb": filepath.Join(data, "jetbox_summaries_proto.pb")} {
		b, err := os.ReadFile(filepath.Join(fixtures, src))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	payload := func(event, transcriptPath string, extra map[string]any) string {
		m := map[string]any{"hookEventName": event, "conversationId": id, "transcriptPath": transcriptPath, "cwd": "/home/me/proj", "workspacePaths": []string{"/home/me/proj"}, "modelName": "gemini-4-neon-high"}
		for k, v := range extra {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	post := func(body string) {
		t.Helper()
		if code, out := e.post("/hook/antigravity", body); code != 200 || len(out) != 0 {
			t.Fatalf("code %d reply %v, want 200 {}", code, out)
		}
	}
	notes := func() []string {
		e.l.noteMu.Lock()
		defer e.l.noteMu.Unlock()
		var out []string
		for _, n := range e.l.notes {
			out = append(out, n.SessionKey+" "+n.Kind+":"+n.Text)
		}
		return out
	}

	// Events of the app and the IDE, which share hooks.json, and a
	// transcript outside the home: answered, nothing registered.
	post(payload("PreInvocation", filepath.Join(home, ".gemini", "antigravity", "brain", id, ".system_generated", "logs", "transcript_full.jsonl"), map[string]any{"invocationNum": 0}))
	post(payload("PreInvocation", filepath.Join(t.TempDir(), "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript_full.jsonl"), map[string]any{"invocationNum": 0}))
	if n := len(e.reg.Sessions()); n != 0 {
		t.Fatalf("%d sessions registered from events that are not the CLI's", n)
	}

	// The prompt of a resumed conversation: no SessionStart came first.
	post(payload("PreInvocation", path, map[string]any{"invocationNum": 0, "initialNumSteps": 9}))
	s, ok := e.reg.Get(key)
	if !ok {
		t.Fatal("session not registered")
	}
	if s.Provider != "antigravity" || s.Status != transcript.StatusBusy || s.Cwd != "/home/me/proj" || s.TranscriptPath != path || !strings.HasPrefix(s.Title, "Append a new line") {
		t.Fatalf("session = %+v", s)
	}
	// A later model call of the same turn changes nothing.
	post(payload("PreInvocation", path, map[string]any{"invocationNum": 1, "initialNumSteps": 11}))
	// The turn stops but a background task still runs: not done.
	post(payload("Stop", path, map[string]any{"fullyIdle": false, "terminationReason": "NO_TOOL_CALL"}))
	if s, _ := e.reg.Get(key); s.Status != transcript.StatusBusy {
		t.Fatalf("status with a task still running = %s", s.Status)
	}
	post(payload("Stop", path, map[string]any{"fullyIdle": true, "terminationReason": "NO_TOOL_CALL"}))
	if s, _ := e.reg.Get(key); s.Status != transcript.StatusIdle {
		t.Fatalf("status after the turn = %s", s.Status)
	}
	deadline := time.Now().Add(6 * time.Second)
	for len(notes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	got := notes()
	if len(got) != 1 || !strings.HasPrefix(got[0], key+" done:Append a new line") {
		t.Fatalf("notices = %q", got)
	}

	if code, _ := e.post("/hook/antigravity", `{"hookEventName":`); code != 400 {
		t.Fatalf("malformed body: code %d", code)
	}
}
