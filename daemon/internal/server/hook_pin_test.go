package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

// These tests pin what the local hook endpoints do with the payloads Claude
// Code and Codex send: the session status that results, the notices raised
// and the JSON handed back to the CLI.

const (
	hookSession = "11111111-2222-3333-4444-555555555555"
	hookKey     = "claude:" + hookSession
)

type hookEnv struct {
	t          *testing.T
	l          *Local
	reg        *core.Registry
	h          http.Handler
	transcript string
}

// newHookEnv builds a local API over a registry whose only Claude profile
// is an empty home holding one transcript.
func newHookEnv(t *testing.T, tune func(*config.Config)) *hookEnv {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	path := filepath.Join(home, ".claude", "projects", "-home-me-proj", hookSession+".jsonl")
	b, err := os.ReadFile(filepath.Join("..", "provider", "claude", "testdata", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Cswap.Binary = filepath.Join(home, "no-cswap") // never run the real one
	cfg.Tmux.Binary = filepath.Join(home, "no-tmux")
	if tune != nil {
		tune(cfg)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := core.New(cfg, log)
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := NewLocal(cfg, reg, store, New(cfg, reg, store, log, false), log)
	return &hookEnv{t: t, l: l, reg: reg, h: l.routes(), transcript: path}
}

// claude builds a Claude Code hook payload for the test session.
func (e *hookEnv) claude(event string, extra map[string]any) string {
	m := map[string]any{"session_id": hookSession, "transcript_path": e.transcript, "cwd": "/home/me/proj", "hook_event_name": event}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// post sends body to path and returns the status code and decoded reply.
func (e *hookEnv) post(path, body string) (int, map[string]any) {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(body)))
	var out map[string]any
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("reply to %s is not JSON: %q", path, rec.Body.String())
		}
	}
	return rec.Code, out
}

// hook posts a Claude event and requires the empty reply.
func (e *hookEnv) hook(event string, extra map[string]any) {
	e.t.Helper()
	code, out := e.post("/hook", e.claude(event, extra))
	if code != 200 || len(out) != 0 {
		e.t.Fatalf("%s: code %d reply %v, want 200 {}", event, code, out)
	}
}

func (e *hookEnv) status() string {
	e.t.Helper()
	s, ok := e.reg.Get(hookKey)
	if !ok {
		e.t.Fatal("session not registered")
	}
	return s.Status
}

func (e *hookEnv) wantStatus(want string) {
	e.t.Helper()
	if got := e.status(); got != want {
		e.t.Fatalf("status = %s, want %s", got, want)
	}
}

// notes returns the notices raised so far as "kind:text".
func (e *hookEnv) notes() []string {
	e.l.noteMu.Lock()
	defer e.l.noteMu.Unlock()
	var out []string
	for _, n := range e.l.notes {
		if n.SessionKey != hookKey && !strings.HasPrefix(n.SessionKey, "codex:") {
			e.t.Errorf("note for %q", n.SessionKey)
		}
		out = append(out, n.Kind+":"+n.Text)
	}
	return out
}

func (e *hookEnv) wantNotes(want ...string) {
	e.t.Helper()
	if got := e.notes(); !reflect.DeepEqual(got, want) {
		e.t.Fatalf("notes = %q, want %q", got, want)
	}
}

func TestPinClaudeHookLifecycle(t *testing.T) {
	e := newHookEnv(t, nil)
	if _, ok := e.reg.Get(hookKey); ok {
		t.Fatal("session exists before any hook")
	}
	e.hook("SessionStart", map[string]any{"source": "startup"})
	e.wantStatus(transcript.StatusIdle)
	s, _ := e.reg.Get(hookKey)
	if s.Provider != "claude" || s.ID != hookSession || s.Cwd != "/home/me/proj" || s.Repo != "proj" || !s.Running || s.TranscriptPath != e.transcript || s.Kind != "interactive" {
		t.Fatalf("registered session = %+v", s)
	}
	if s.Title != "fix-login-bug" || s.Branch != "main" || s.Model != "claude-fable-5-1" {
		t.Fatalf("summary not applied: title %q branch %q model %q", s.Title, s.Branch, s.Model)
	}

	e.hook("UserPromptSubmit", map[string]any{"prompt": "go", "permission_mode": "plan"})
	e.wantStatus(transcript.StatusBusy)
	if s, _ := e.reg.Get(hookKey); s.PermissionMode != "plan" {
		t.Fatalf("permission mode = %q", s.PermissionMode)
	}
	e.hook("UserPromptSubmit", map[string]any{"permission_mode": "not-a-mode"})
	if s, _ := e.reg.Get(hookKey); s.PermissionMode != "plan" {
		t.Fatalf("an unknown mode replaced the known one: %q", s.PermissionMode)
	}

	e.hook("Notification", map[string]any{"notification_type": "permission_prompt", "message": "Claude needs your permission"})
	e.wantStatus(transcript.StatusWaitingPermission)
	e.wantNotes()

	e.hook("PermissionDenied", map[string]any{"tool_name": "Bash"})
	if s, _ := e.reg.Get(hookKey); s.LastDenied == nil || s.LastDenied.Tool != "Bash" {
		t.Fatalf("last denied = %+v", s.LastDenied)
	}

	e.hook("PostModelSwitch", nil)
	e.hook("SomeFutureEvent", nil)
	e.wantStatus(transcript.StatusWaitingPermission)

	e.hook("Stop", nil)
	e.wantStatus(transcript.StatusIdle)
	e.wantNotes() // the done notice waits out the debounce
	deadline := time.Now().Add(6 * time.Second)
	for len(e.notes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	e.wantNotes("done:fix-login-bug")

	e.hook("SessionEnd", map[string]any{"reason": "exit"})
	e.wantStatus(transcript.StatusExited)
}

// Claude Code sends idle_prompt once its prompt has been quiet for a minute,
// also while a background agent is still working. It asks nothing: the
// session reads as idle, not as waiting for an answer, and the most it sends
// is the done notice of a turn end, once.
func TestPinClaudeHookIdleNotice(t *testing.T) {
	e := newHookEnv(t, nil)
	e.hook("SessionStart", nil)
	e.hook("UserPromptSubmit", map[string]any{"prompt": "go"})
	e.wantStatus(transcript.StatusBusy)
	e.hook("Notification", map[string]any{"notification_type": "idle_prompt", "message": "Claude is waiting for your input"})
	e.wantStatus(transcript.StatusIdle)
	e.wantNotes() // no input notice; the done notice waits out the debounce
	deadline := time.Now().Add(6 * time.Second)
	for len(e.notes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	e.wantNotes("done:fix-login-bug")
	e.hook("Notification", map[string]any{"notification_type": "idle_prompt", "message": "again"})
	e.wantStatus(transcript.StatusIdle)
	e.wantNotes("done:fix-login-bug")

	// An open permission prompt is not closed by it.
	e.hook("Notification", map[string]any{"notification_type": "permission_prompt", "message": "Claude needs your permission"})
	e.hook("Notification", map[string]any{"notification_type": "idle_prompt", "message": "again"})
	e.wantStatus(transcript.StatusWaitingPermission)
}

func TestPinClaudeHookInputNotice(t *testing.T) {
	for _, typ := range []string{"agent_needs_input", "elicitation_dialog"} {
		e := newHookEnv(t, nil)
		e.hook("SessionStart", nil)
		e.hook("Notification", map[string]any{"notification_type": typ, "message": "Claude is waiting for your input"})
		e.wantStatus(transcript.StatusWaitingInput)
		e.wantNotes("input:Claude is waiting for your input")
		// One input notice per wait.
		e.hook("Notification", map[string]any{"notification_type": typ, "message": "again"})
		e.wantNotes("input:Claude is waiting for your input")
	}
	e := newHookEnv(t, nil)
	e.hook("SessionStart", nil)
	e.hook("Notification", map[string]any{"notification_type": "auth_success", "message": "x"})
	e.wantStatus(transcript.StatusIdle)
	e.wantNotes()
}

func TestPinClaudeHookQuestion(t *testing.T) {
	e := newHookEnv(t, nil)
	e.hook("SessionStart", nil)
	questions := map[string]any{"questions": []any{map[string]any{
		"question": "Which layout?", "header": "Layout", "multiSelect": false,
		"options": []any{map[string]any{"label": "Grid", "description": "Two columns"}, map[string]any{"label": "List", "description": "One column"}},
	}}}
	e.hook("PermissionRequest", map[string]any{"tool_name": "AskUserQuestion", "tool_input": questions})
	e.wantStatus(transcript.StatusWaitingInput)
	s, _ := e.reg.Get(hookKey)
	if s.Question == nil || len(s.Question.Questions) != 1 || s.Question.Questions[0].Question != "Which layout?" || len(s.Question.Questions[0].Options) != 2 {
		t.Fatalf("question = %+v", s.Question)
	}
	e.wantNotes("input:Which layout?")
	if n := len(e.reg.Permissions().Pending()); n != 0 {
		t.Fatalf("%d permission requests for a question", n)
	}
	// The CLI reports the open dialog as a permission prompt; it stays a question.
	e.hook("Notification", map[string]any{"notification_type": "permission_prompt"})
	e.wantStatus(transcript.StatusWaitingInput)
	// The answer shows as the tool finishing.
	e.hook("PostToolUse", map[string]any{"tool_name": "AskUserQuestion"})
	e.wantStatus(transcript.StatusBusy)
	if s, _ := e.reg.Get(hookKey); s.Question != nil {
		t.Fatal("question still pending")
	}
}

func TestPinClaudeHookPlanApproval(t *testing.T) {
	e := newHookEnv(t, nil)
	e.hook("SessionStart", nil)
	// Subscribed, so an ordinary request would be held; the plan dialog never is.
	if _, _, err := e.reg.Subscribe(hookKey, 0, 10); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.hook("PermissionRequest", map[string]any{"tool_name": "ExitPlanMode", "tool_input": map[string]any{"plan": "1. do it"}})
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("plan approval was held for %s", d)
	}
	e.wantStatus(transcript.StatusWaitingPermission)
	e.wantNotes("permission:ExitPlanMode")
	if n := len(e.reg.Permissions().Pending()); n != 0 {
		t.Fatalf("%d hook-held requests for a plan", n)
	}
}

func TestPinClaudeHookPermissionNotHeld(t *testing.T) {
	e := newHookEnv(t, nil)
	e.hook("SessionStart", nil)
	// Nobody is watching and no device opened the session: do not stall.
	start := time.Now()
	e.hook("PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}})
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("held for %s with nobody watching", d)
	}
	e.wantStatus(transcript.StatusWaitingPermission)
	e.wantNotes("permission:Bash")
}

func TestPinClaudeHookPermissionHeld(t *testing.T) {
	for _, behavior := range []string{"allow", "deny"} {
		e := newHookEnv(t, nil)
		e.hook("SessionStart", nil)
		if _, _, err := e.reg.Subscribe(hookKey, 0, 10); err != nil {
			t.Fatal(err)
		}
		type reply struct {
			code int
			out  map[string]any
		}
		done := make(chan reply, 1)
		go func() {
			code, out := e.post("/hook", e.claude("PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "rm -rf build"}}))
			done <- reply{code, out}
		}()
		var pending []core.PermissionRequest
		deadline := time.Now().Add(3 * time.Second)
		for len(pending) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			pending = e.reg.Permissions().Pending()
		}
		if len(pending) != 1 {
			t.Fatalf("pending = %+v", pending)
		}
		p := pending[0]
		if p.SessionKey != hookKey || p.ToolName != "Bash" || p.Cwd != "/home/me/proj" || fmt.Sprint(p.ToolInput["command"]) != "rm -rf build" {
			t.Fatalf("request = %+v", p)
		}
		e.wantStatus(transcript.StatusWaitingPermission)
		select {
		case r := <-done:
			t.Fatalf("hook returned before the answer: %+v", r)
		default:
		}
		if err := e.reg.Permissions().Answer(p.ID, behavior); err != nil {
			t.Fatal(err)
		}
		r := <-done
		want := map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": map[string]any{"behavior": behavior}}}
		if r.code != 200 || !reflect.DeepEqual(r.out, want) {
			t.Fatalf("%s: code %d reply %v, want %v", behavior, r.code, r.out, want)
		}
		e.wantStatus(transcript.StatusBusy)
		e.wantNotes("permission:Bash")
	}
}

func TestPinClaudeHookPermissionTimesOut(t *testing.T) {
	e := newHookEnv(t, func(c *config.Config) { c.Hooks.PermissionTimeoutS = 1 })
	e.hook("SessionStart", nil)
	if _, _, err := e.reg.Subscribe(hookKey, 0, 10); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	// No decision: the CLI falls back to its own dialog.
	e.hook("PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}})
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Fatalf("returned after %s, want about 1s", d)
	}
	e.wantStatus(transcript.StatusWaitingPermission)
	if n := len(e.reg.Permissions().Pending()); n != 0 {
		t.Fatalf("%d requests left pending", n)
	}
}

func TestPinClaudeHookRejects(t *testing.T) {
	e := newHookEnv(t, nil)
	for name, body := range map[string]string{
		"not json":           `{"session_id":`,
		"no session id":      `{"transcript_path":"` + e.transcript + `","hook_event_name":"Stop"}`,
		"no transcript path": `{"session_id":"` + hookSession + `","hook_event_name":"Stop"}`,
	} {
		if code, _ := e.post("/hook", body); code != 400 {
			t.Errorf("%s: code %d, want 400", name, code)
		}
	}
	// A transcript outside every watched profile is answered but ignored.
	outside := filepath.Join(t.TempDir(), "projects", "x", hookSession+".jsonl")
	b, _ := json.Marshal(map[string]any{"session_id": hookSession, "transcript_path": outside, "cwd": "/x", "hook_event_name": "SessionStart"})
	if code, out := e.post("/hook", string(b)); code != 200 || len(out) != 0 {
		t.Fatalf("outside transcript: code %d reply %v", code, out)
	}
	if n := len(e.reg.Sessions()); n != 0 {
		t.Fatalf("%d sessions registered from rejected hooks", n)
	}
}

func TestPinCodexNotify(t *testing.T) {
	e := newHookEnv(t, nil)
	const key = "codex:019e0738-fdee-7f73-8499-2f32eb007778"
	e.reg.RegisterFromHook("codex", "019e0738-fdee-7f73-8499-2f32eb007778", filepath.Join(t.TempDir(), "rollout.jsonl"), "/home/me/proj")
	if s, _ := e.reg.Get(key); s.Status != transcript.StatusBusy {
		t.Fatalf("status before notify = %s", s.Status)
	}
	code, out := e.post("/codex-notify", `{"type":"agent-turn-complete","thread-id":"019e0738-fdee-7f73-8499-2f32eb007778","turn-id":"t1","cwd":"/home/me/proj","input-messages":["list files"],"last-assistant-message":"Two files.\nSecond line."}`)
	if code != 200 || len(out) != 0 {
		t.Fatalf("code %d reply %v", code, out)
	}
	if s, _ := e.reg.Get(key); s.Status != transcript.StatusIdle {
		t.Fatalf("status after notify = %s", s.Status)
	}
	deadline := time.Now().Add(6 * time.Second)
	for len(e.notes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	e.wantNotes("done:Two files.")

	// No thread id, an unknown thread and a malformed body.
	if code, out := e.post("/codex-notify", `{"type":"agent-turn-complete"}`); code != 200 || len(out) != 0 {
		t.Fatalf("no thread id: code %d reply %v", code, out)
	}
	if code, out := e.post("/codex-notify", `{"type":"agent-turn-complete","thread-id":"unknown"}`); code != 200 || len(out) != 0 {
		t.Fatalf("unknown thread: code %d reply %v", code, out)
	}
	if _, ok := e.reg.Get("codex:unknown"); ok {
		t.Fatal("a notify created a session")
	}
	if code, _ := e.post("/codex-notify", `{"type":`); code != 400 {
		t.Fatalf("malformed body: code %d", code)
	}
}

// hello.features keeps one switch per provider next to the daemon's own.
func TestPinHelloFeatures(t *testing.T) {
	e := newHookEnv(t, nil)
	got := e.l.srv.features(t.Context())
	want := map[string]bool{"claude": true, "codex": true, "antigravity": true, "copilot": true, "opencode": true, "push": false, "tmux": false, "run_detached": false, "files_http": true, "close": false, "terminals": false, "interrupt": true, "run_input": false}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("features = %v, want %v", got, want)
	}
	off := false
	e = newHookEnv(t, func(c *config.Config) { c.Codex.Enabled = &off; c.Push.RelayURL = "https://relay.example" })
	got = e.l.srv.features(t.Context())
	want = map[string]bool{"claude": true, "codex": false, "antigravity": true, "copilot": true, "opencode": true, "push": true, "tmux": false, "run_detached": false, "files_http": true, "close": false, "terminals": false, "interrupt": true, "run_input": false}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("features = %v, want %v", got, want)
	}
}

func TestHelloProviders(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	off := false
	e := newHookEnv(t, func(c *config.Config) {
		c.Claude.Binary = bin
		c.Codex.Binary = filepath.Join(t.TempDir(), "missing-codex")
		c.Codex.Enabled = &off
		c.Antigravity.Binary = filepath.Join(t.TempDir(), "missing-agy")
		c.Copilot.Binary = filepath.Join(t.TempDir(), "missing-copilot")
		c.Opencode.Binary = filepath.Join(t.TempDir(), "missing-opencode")
	})
	got := e.l.srv.providers()
	if len(got) != 5 || got[0].ID != "claude" || got[1].ID != "codex" || got[2].ID != "antigravity" || got[3].ID != "copilot" || got[4].ID != "opencode" {
		t.Fatalf("providers = %+v", got)
	}
	if o := got[4]; o.Label != "OpenCode" || !o.Enabled || o.Installed || o.Caps.Hooks {
		t.Fatalf("opencode = %+v", o)
	}
	c, x, a, g := got[0], got[1], got[2], got[3]
	if g.Label != "Copilot" || !g.Enabled || g.Installed || !g.Caps.Approvals || !g.Caps.ModeSwitch || g.Caps.Questions || len(g.Caps.Modes) != 3 || g.Caps.Modes[0] != "interactive" {
		t.Fatalf("copilot = %+v", g)
	}
	// Prompts and the mode are read off its terminal screen; it has no
	// question flow, queue or subagents.
	if a.Label != "Antigravity" || !a.Enabled || a.Installed || !a.Caps.Approvals || !a.Caps.ModeSwitch || a.Caps.Questions || a.Caps.Queue || len(a.Caps.Modes) != 4 || a.Caps.Modes[0] != "default" || !a.Caps.Hooks {
		t.Fatalf("antigravity = %+v", a)
	}
	if c.Label != "Claude" || !c.Enabled || !c.Installed || !c.Caps.Approvals || !c.Caps.Questions || !c.Caps.ModeSwitch || len(c.Caps.Modes) == 0 {
		t.Fatalf("claude = %+v", c)
	}
	if x.Label != "Codex" || x.Enabled || x.Installed || x.Caps.Approvals || x.Caps.Questions || len(x.Caps.Modes) != 0 || !x.Caps.Hooks {
		t.Fatalf("codex = %+v", x)
	}
	// The models are sent once they have been read; a disabled provider
	// is not asked.
	if len(c.Models) != 0 {
		t.Fatalf("models before a read: %+v", c.Models)
	}
	e.reg.RefreshModels(t.Context())
	got = e.l.srv.providers()
	if m := got[0].Models; len(m) < 3 || m[0].ID != "fable" || m[0].Label == "" {
		t.Fatalf("claude models = %+v", m)
	}
	if m := got[1].Models; len(m) != 0 {
		t.Fatalf("models of a disabled provider = %+v", m)
	}
	b, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"codex","label":"Codex","enabled":false,"installed":false,"caps":{"hooks":true,"efforts":["low","medium","high","xhigh","max"]}}`; string(b) != want {
		t.Fatalf("wire form = %s, want %s", b, want)
	}
}
