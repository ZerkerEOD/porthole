package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// The hook endpoint with a provider that has no CLI behind it: what an
// event does must follow from its provider.HookEvent alone.

type fakeHookEnv struct {
	t    *testing.T
	l    *Local
	reg  *core.Registry
	h    http.Handler
	fake *providertest.Fake
	path string // transcript of session s1
}

func newFakeHookEnv(t *testing.T) *fakeHookEnv {
	t.Helper()
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{Hooks: true, PromptHook: true, Approvals: true}}
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path, err := f.WriteTranscript("s1", transcript.Event{Type: transcript.TypeMeta, TS: ts, Meta: map[string]any{"cwd": "/work/repo", "title": "fake title"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Cswap.Binary = filepath.Join(f.Home, "no-cswap")
	cfg.Tmux.Binary = filepath.Join(f.Home, "no-tmux")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := core.NewWith(cfg, log, []provider.Provider{providertest.FakeHooks{Fake: f}})
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := NewLocal(cfg, reg, store, New(cfg, reg, store, log, false), log)
	return &fakeHookEnv{t: t, l: l, reg: reg, h: l.routes(), fake: f, path: path}
}

func (e *fakeHookEnv) post(path string, payload map[string]any) (int, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(payload)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(string(b))))
	var out map[string]any
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("reply is not JSON: %q", rec.Body.String())
		}
	}
	return rec.Code, out
}

// event posts a hook event for session s1 and requires the empty reply.
func (e *fakeHookEnv) event(kind string, extra map[string]any) {
	e.t.Helper()
	m := map[string]any{"event": kind, "session": "s1", "transcript": e.path, "cwd": "/work/repo"}
	for k, v := range extra {
		m[k] = v
	}
	if code, out := e.post("/hook/fake", m); code != 200 || len(out) != 0 {
		e.t.Fatalf("%s: code %d reply %v", kind, code, out)
	}
}

func (e *fakeHookEnv) wantStatus(want string) {
	e.t.Helper()
	s, ok := e.reg.Get("fake:s1")
	if !ok {
		e.t.Fatal("session not registered")
	}
	if s.Status != want {
		e.t.Fatalf("status = %s, want %s", s.Status, want)
	}
}

func (e *fakeHookEnv) notes() []string {
	e.l.noteMu.Lock()
	defer e.l.noteMu.Unlock()
	var out []string
	for _, n := range e.l.notes {
		out = append(out, n.Provider+"/"+n.Kind+":"+n.Text)
	}
	return out
}

func TestFakeHookRoutes(t *testing.T) {
	e := newFakeHookEnv(t)
	// Only the provider's own route exists: the legacy paths belong to the
	// providers that declare them.
	for _, path := range []string{"/hook", "/codex-notify", "/hook/claude", "/hook/other"} {
		if code, _ := e.post(path, map[string]any{"event": "stop", "session": "s1"}); code != 404 {
			t.Errorf("POST %s: code %d, want 404", path, code)
		}
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("POST", "/hook/fake", strings.NewReader("{")))
	if rec.Code != 400 {
		t.Errorf("malformed payload: code %d, want 400", rec.Code)
	}
}

func TestFakeHookEvents(t *testing.T) {
	e := newFakeHookEnv(t)
	e.event(provider.HookSessionStart, nil)
	e.wantStatus(transcript.StatusIdle)
	if s, _ := e.reg.Get("fake:s1"); s.Provider != "fake" || s.Title != "fake title" || s.Cwd != "/work/repo" || s.TranscriptPath != e.path {
		t.Fatalf("registered session = %+v", s)
	}
	e.event(provider.HookPrompt, nil)
	e.wantStatus(transcript.StatusBusy)
	e.event(provider.HookWaitingPermission, nil)
	e.wantStatus(transcript.StatusWaitingPermission)
	e.event(provider.HookWaitingInput, map[string]any{"message": "pick one"})
	e.wantStatus(transcript.StatusWaitingInput)
	e.event(provider.HookDenied, map[string]any{"tool": "shell"})
	if s, _ := e.reg.Get("fake:s1"); s.LastDenied == nil || s.LastDenied.Tool != "shell" {
		t.Fatalf("last denied = %+v", s.LastDenied)
	}
	e.event(provider.HookModelSwitch, nil)
	e.event("", nil) // an event the daemon ignores
	e.wantStatus(transcript.StatusWaitingInput)
	e.event(provider.HookStop, map[string]any{"message": "all done"})
	e.wantStatus(transcript.StatusIdle)
	e.event(provider.HookSessionEnd, nil)
	e.wantStatus(transcript.StatusExited)
	if got, want := e.notes(), []string{"fake/input:pick one"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("notes = %q, want %q", got, want)
	}
}

func TestFakeHookQuestionAndPlan(t *testing.T) {
	e := newFakeHookEnv(t)
	e.event(provider.HookSessionStart, nil)
	e.event(provider.HookQuestion, map[string]any{"tool": "ask", "input": map[string]any{"questions": []any{map[string]any{
		"question": "Which one?", "header": "Pick", "options": []any{map[string]any{"label": "A"}, map[string]any{"label": "B"}},
	}}}})
	e.wantStatus(transcript.StatusWaitingInput)
	if s, _ := e.reg.Get("fake:s1"); s.Question == nil || s.Question.Questions[0].Question != "Which one?" {
		t.Fatalf("question = %+v", s.Question)
	}
	e.event(provider.HookWaitingPermission, nil) // the dialog itself; still a question
	e.wantStatus(transcript.StatusWaitingInput)
	e.event(provider.HookQuestionClosed, nil)
	e.wantStatus(transcript.StatusBusy)

	e.event(provider.HookPlanRequest, map[string]any{"tool": "plan"})
	e.wantStatus(transcript.StatusWaitingPermission)
	if n := len(e.reg.Permissions().Pending()); n != 0 {
		t.Fatalf("%d requests held for a plan", n)
	}
	if got, want := e.notes(), []string{"fake/input:Which one?", "fake/permission:plan"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("notes = %q, want %q", got, want)
	}
}

// The idle notice asks nothing of the user. It ends a turn the stop hook
// did not report, sends no input notice, and leaves an open permission
// prompt or question as it is.
func TestFakeHookIdle(t *testing.T) {
	e := newFakeHookEnv(t)
	e.event(provider.HookSessionStart, nil)
	e.event(provider.HookPrompt, nil)
	e.event(provider.HookIdle, nil)
	e.wantStatus(transcript.StatusIdle)

	e.event(provider.HookPrompt, nil)
	e.event(provider.HookWaitingPermission, nil)
	e.event(provider.HookIdle, nil)
	e.wantStatus(transcript.StatusWaitingPermission)

	e.event(provider.HookPrompt, nil)
	e.event(provider.HookQuestion, map[string]any{"tool": "ask", "input": map[string]any{"questions": []any{map[string]any{
		"question": "Which one?", "header": "Pick", "options": []any{map[string]any{"label": "A"}, map[string]any{"label": "B"}},
	}}}})
	e.event(provider.HookIdle, nil)
	e.wantStatus(transcript.StatusWaitingInput)
	if s, _ := e.reg.Get("fake:s1"); s.Question == nil {
		t.Fatal("the idle notice closed an open question")
	}
	if got, want := e.notes(), []string{"fake/input:Which one?"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("notes = %q, want %q", got, want)
	}
}

// A held permission request is answered in the provider's own reply form.
func TestFakeHookPermissionDecision(t *testing.T) {
	e := newFakeHookEnv(t)
	e.event(provider.HookSessionStart, nil)
	if _, _, err := e.reg.Subscribe("fake:s1", 0, 10); err != nil {
		t.Fatal(err)
	}
	type reply struct {
		code int
		out  map[string]any
	}
	done := make(chan reply, 1)
	go func() {
		code, out := e.post("/hook/fake", map[string]any{"event": provider.HookPermissionRequest, "session": "s1", "transcript": e.path, "cwd": "/work/repo", "tool": "shell", "input": map[string]any{"command": "make"}})
		done <- reply{code, out}
	}()
	var pending []core.PermissionRequest
	for deadline := time.Now().Add(3 * time.Second); len(pending) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		pending = e.reg.Permissions().Pending()
	}
	if len(pending) != 1 || pending[0].SessionKey != "fake:s1" || pending[0].ToolName != "shell" {
		t.Fatalf("pending = %+v", pending)
	}
	if err := e.reg.Permissions().Answer(pending[0].ID, "deny"); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if want := map[string]any{"fake_decision": "deny"}; r.code != 200 || !reflect.DeepEqual(r.out, want) {
		t.Fatalf("code %d reply %v, want %v", r.code, r.out, want)
	}
}

// A hook can only register a session whose transcript is in the provider's
// own store, and an event without a transcript never creates one.
func TestFakeHookCannotRegisterArbitraryPaths(t *testing.T) {
	e := newFakeHookEnv(t)
	outside := filepath.Join(t.TempDir(), "sessions", "s9.jsonl")
	for name, payload := range map[string]map[string]any{
		"outside the store":      {"event": provider.HookSessionStart, "session": "s9", "transcript": outside},
		"a system file":          {"event": provider.HookSessionStart, "session": "s9", "transcript": "/etc/passwd"},
		"dot-dot out of store":   {"event": provider.HookSessionStart, "session": "s9", "transcript": filepath.Join(e.fake.Store(), "..", "..", "x.jsonl")},
		"relative path":          {"event": provider.HookSessionStart, "session": "s9", "transcript": "sessions/s9.jsonl"},
		"no transcript at all":   {"event": provider.HookStop, "session": "s9", "message": "x"},
		"no session id":          {"event": provider.HookSessionStart, "transcript": e.path},
		"permission, no session": {"event": provider.HookPermissionRequest, "tool": "shell"},
	} {
		if code, out := e.post("/hook/fake", payload); code != 200 || len(out) != 0 {
			t.Errorf("%s: code %d reply %v, want 200 {}", name, code, out)
		}
	}
	if ss := e.reg.Sessions(); len(ss) != 0 {
		t.Fatalf("sessions registered: %+v", ss)
	}
}

func TestFakeProviderInHello(t *testing.T) {
	e := newFakeHookEnv(t)
	if got, want := e.l.srv.features(t.Context()), map[string]bool{"fake": true, "push": false, "tmux": false, "run_detached": false, "files_http": true, "close": false, "terminals": false, "interrupt": true, "run_input": false}; !reflect.DeepEqual(got, want) {
		t.Fatalf("features = %v, want %v", got, want)
	}
	got := e.l.srv.providers()
	if len(got) != 1 || got[0].ID != "fake" || got[0].Label != "Fake" || !got[0].Enabled || got[0].Installed || !got[0].Caps.Approvals {
		t.Fatalf("providers = %+v", got)
	}
}
