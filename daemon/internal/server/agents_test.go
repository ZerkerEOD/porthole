package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/claude"
)

// agentEnv is a daemon with Claude Code and one agent of the owner's built
// on it, whose home is <home>/.claude-q.
type agentEnv struct {
	t           *testing.T
	l           *Local
	srv         *Server
	reg         *core.Registry
	home, qHome string
}

func newAgentEnv(t *testing.T) *agentEnv {
	t.Helper()
	home := t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	qHome := filepath.Join(home, ".claude-q")
	for _, d := range []string{filepath.Join(home, ".claude", "projects", "-w"), filepath.Join(qHome, "projects", "-w")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	base, agents, skipped := claude.Provider{}.WithInstances([]provider.InstanceSpec{{ID: "chamber", Label: "Qwen (Chamber)", Base: claude.Name, Home: qHome, Launch: []string{"no-such-launcher", "--"}}})
	if len(agents) != 1 {
		t.Fatalf("agent skipped: %v", skipped)
	}
	cfg := config.Default()
	cfg.Cswap.Binary = filepath.Join(home, "no-cswap")
	cfg.Tmux.Binary = filepath.Join(home, "no-tmux")
	cfg.Claude.Binary = filepath.Join(home, "no-claude")
	cfg.Agents = []config.AgentConfig{{ID: "chamber", Label: "Qwen (Chamber)", Base: claude.Name, Home: qHome, Launch: []string{"no-such-launcher", "--"}, Color: "#7AA2F7", Models: []string{"qwen3.8-flash-next"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := core.NewWith(cfg, log, []provider.Provider{base, agents[0]})
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, reg, store, log, false)
	return &agentEnv{t: t, l: NewLocal(cfg, reg, store, srv, log), srv: srv, reg: reg, home: home, qHome: qHome}
}

func (e *agentEnv) hook(route, id, transcript, event string) int {
	e.t.Helper()
	m := map[string]any{"session_id": id, "cwd": "/w", "hook_event_name": event}
	if transcript != "" {
		m["transcript_path"] = transcript
	}
	b, _ := json.Marshal(m)
	rec := httptest.NewRecorder()
	e.l.routes().ServeHTTP(rec, httptest.NewRequest("POST", route, strings.NewReader(string(b))))
	return rec.Code
}

// The CLI of an agent runs the hook command Claude Code has installed, so
// its events arrive on Claude Code's route. Whose session an event is
// about follows from where the session is kept.
func TestAHookGoesToTheAgentThatKeepsTheSession(t *testing.T) {
	e := newAgentEnv(t)
	qFile := filepath.Join(e.qHome, "projects", "-w", "q1.jsonl")
	ownFile := filepath.Join(e.home, ".claude", "projects", "-w", "c1.jsonl")

	if code := e.hook("/hook", "q1", qFile, "SessionStart"); code != 200 {
		t.Fatalf("code %d", code)
	}
	if _, ok := e.reg.Get("chamber:q1"); !ok {
		t.Error("the session in the agent's home was not registered as the agent's")
	}
	if _, ok := e.reg.Get("claude:q1"); ok {
		t.Error("a Claude session was made up for the agent's session")
	}
	if e.hook("/hook", "c1", ownFile, "SessionStart"); !has(e.reg, "claude:c1") || has(e.reg, "chamber:c1") {
		t.Error("a session in Claude Code's own home is Claude Code's")
	}
	// The agent's own route says the same about both.
	q2 := filepath.Join(e.qHome, "projects", "-w", "q2.jsonl")
	c2 := filepath.Join(e.home, ".claude", "projects", "-w", "c2.jsonl")
	if e.hook("/hook/chamber", "q2", q2, "SessionStart"); !has(e.reg, "chamber:q2") {
		t.Error("/hook/chamber did not register the agent's session")
	}
	if e.hook("/hook/chamber", "c2", c2, "SessionStart"); !has(e.reg, "claude:c2") || has(e.reg, "chamber:c2") {
		t.Error("/hook/chamber made a Claude Code session the agent's")
	}
	// Later events of the session reach the same one.
	e.hook("/hook", "q1", qFile, "UserPromptSubmit")
	if s, _ := e.reg.Get("chamber:q1"); s.Status != "busy" {
		t.Errorf("status of chamber:q1 after a prompt = %q", s.Status)
	}
	e.hook("/hook", "q1", qFile, "Stop")
	if s, _ := e.reg.Get("chamber:q1"); s.Status != "idle" {
		t.Errorf("status of chamber:q1 after Stop = %q", s.Status)
	}
	if has(e.reg, "claude:q1") {
		t.Error("a later event made up a Claude session")
	}
	// A transcript that neither keeps changes nothing.
	if e.hook("/hook", "x1", filepath.Join(e.home, "elsewhere", "x1.jsonl"), "SessionStart"); has(e.reg, "claude:x1") || has(e.reg, "chamber:x1") {
		t.Error("a transcript outside every home was accepted")
	}
}

func has(r *core.Registry, key string) bool {
	_, ok := r.Get(key)
	return ok
}

func TestAnAgentInTheProviderList(t *testing.T) {
	e := newAgentEnv(t)
	byID := map[string]ProviderInfo{}
	var order []string
	for _, p := range e.srv.providers() {
		byID[p.ID] = p
		order = append(order, p.ID)
	}
	if strings.Join(order, ",") != "claude,chamber" {
		t.Fatalf("providers = %v", order)
	}
	c := byID["chamber"]
	if c.Label != "Qwen (Chamber)" || c.Base != "claude" || c.Color != "#7AA2F7" || !c.Enabled {
		t.Errorf("chamber = %+v", c)
	}
	// It is started by its launcher, which is not there.
	if c.Installed {
		t.Error("an agent whose launcher is missing is offered as installed")
	}
	if len(c.Models) != 1 || c.Models[0].ID != "qwen3.8-flash-next" {
		t.Errorf("models = %+v", c.Models)
	}
	if !c.Caps.Approvals || !c.Caps.Subagents {
		t.Errorf("an agent has what its base's sessions support: %+v", c.Caps)
	}
	if b := byID["claude"]; b.Base != "" || b.Color != "" {
		t.Errorf("claude = %+v", b)
	}
	// The switches older apps read name the built-in agents only.
	f := e.srv.features(context.Background())
	if _, ok := f["chamber"]; ok || f["claude"] != true {
		t.Errorf("features = %v", f)
	}
}

// The status line command of Claude Code and of the agents built on it
// posts to one route, the base's.
func TestTheStatusLineRoute(t *testing.T) {
	e := newAgentEnv(t)
	post := func(route, body string) int {
		rec := httptest.NewRecorder()
		e.l.routes().ServeHTTP(rec, httptest.NewRequest("POST", route, strings.NewReader(body)))
		return rec.Code
	}
	input := func(transcript string) string {
		b, _ := json.Marshal(map[string]any{
			"session_id": "s1", "transcript_path": transcript,
			"rate_limits": map[string]any{"five_hour": map[string]any{"used_percentage": 23.5, "resets_at": 1738425600}},
		})
		return string(b)
	}
	own := filepath.Join(e.home, ".claude", "projects", "-w", "s1.jsonl")
	q := filepath.Join(e.qHome, "projects", "-w", "s1.jsonl")
	for name, tc := range map[string]struct {
		route, body string
		want        int
	}{
		"a session of Claude Code":      {"/statusline/claude", input(own), 200},
		"a session of the agent":        {"/statusline/claude", input(q), 200},
		"a transcript nobody keeps":     {"/statusline/claude", input(filepath.Join(e.home, "elsewhere", "s1.jsonl")), 200},
		"no transcript":                 {"/statusline/claude", `{"session_id":"s1"}`, 200},
		"not JSON":                      {"/statusline/claude", `nope`, 400},
		"no session":                    {"/statusline/claude", `{}`, 400},
		"the agent has no route of its": {"/statusline/chamber", input(q), 404},
	} {
		if got := post(tc.route, tc.body); got != tc.want {
			t.Errorf("%s: code %d, want %d", name, got, tc.want)
		}
	}
}

func TestAgentsInTheStatus(t *testing.T) {
	e := newAgentEnv(t)
	e.hook("/hook", "q1", filepath.Join(e.qHome, "projects", "-w", "q1.jsonl"), "SessionStart")
	rec := httptest.NewRecorder()
	e.l.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/status", nil))
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Agents) != 1 {
		t.Fatalf("agents = %+v", st.Agents)
	}
	a := st.Agents[0]
	if a.ID != "chamber" || a.Label != "Qwen (Chamber)" || a.Base != "claude" || a.Home != e.qHome || a.State != "in use" || a.Sessions != 1 || a.Running != 1 {
		t.Errorf("chamber = %+v", a)
	}
}
