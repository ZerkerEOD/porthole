package core

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty"
	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty/crabittytest"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// paneRec records the screens a registry sends its listeners.
type paneRec struct {
	runRec
	mu      sync.Mutex
	screens map[string][]string
}

var sgrTestRe = regexp.MustCompile("\x1b\\[[0-9;:]*m")

func (p *paneRec) Pane(key string, s *term.Screen) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.screens == nil {
		p.screens = map[string][]string{}
	}
	p.screens[key] = append(p.screens[key], sgrTestRe.ReplaceAllString(strings.Join(s.Lines, "\n"), ""))
}

func (p *paneRec) saw(key, want string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.screens[key] {
		if strings.Contains(s, want) {
			return true
		}
	}
	return false
}

// crabittyFixture is a registry whose only terminal is a Crabitty session
// service of the test's own, with a fake agent: a program called "fake"
// that prints a line and waits, found as a session while it runs in repo.
func crabittyFixture(t *testing.T) (r *Registry, cb *crabitty.Client, repo string) {
	t.Helper()
	bin := t.TempDir()
	// The agent is a copy of sleep under its own name: no other process
	// on the machine is taken for it.
	sleep, err := os.ReadFile("/usr/bin/sleep")
	if err != nil {
		if sleep, err = os.ReadFile("/bin/sleep"); err != nil {
			t.Skip("no sleep to stand in for an agent")
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "fakeagent"), sleep, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho agent-ready\nexec fakeagent 600\n"
	if err := os.WriteFile(filepath.Join(bin, "fake"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// Programs run with the service's environment, so the folder of the
	// fake agent is on the path the service is started with.
	cb = crabittytest.New(t, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ws := t.TempDir()
	repo = filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Workspaces = []string{ws}
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), ProcName: "fakeagent"}
	f.Running = func(env provider.LiveEnv) []provider.Live {
		var out []provider.Live
		for _, p := range env.Procs {
			if p.PaneCwd == repo {
				out = append(out, provider.Live{SessionID: "s1", Cwd: repo, PID: p.PID, Status: transcript.StatusIdle, StartedAt: time.Now()})
			}
		}
		return out
	}
	r = NewWith(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), []provider.Provider{f})
	r.tm = term.NewMux(cb)
	r.runDir = filepath.Join(t.TempDir(), "runs")
	r.runPoll = 50 * time.Millisecond
	r.closeGrace = 150 * time.Millisecond
	r.followRetry = 200 * time.Millisecond
	return r, cb, repo
}

func crabPane(t *testing.T, cb *crabitty.Client, id string) (term.Pane, bool) {
	t.Helper()
	panes, _ := cb.ListPanes(context.Background())
	return findPane(panes, id)
}

// An agent started in Crabitty is found in its pane and is controllable:
// its screen is followed, text reaches it, a command runs in a tab of its
// session, and closing it ends the agent and the session.
func TestCrabittySessionEndToEnd(t *testing.T) {
	r, cb, repo := crabittyFixture(t)
	ctx := context.Background()
	rec := &paneRec{}
	r.AddListener(rec)

	ph, err := r.Spawn(ctx, SpawnRequest{Provider: "fake", Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	if ph.Terminal != crabitty.Name || !cb.Owns(ph.PaneID) || !ph.Controllable || !r.startedHere(ph.TmuxSession) {
		t.Fatalf("placeholder %+v", ph)
	}
	// The scan finds the agent's process in the pane and the placeholder
	// turns into its session.
	key := "fake:s1"
	waitFor(t, "the agent's session", func() bool {
		r.scan(ctx)
		s, ok := r.Get(key)
		return ok && s.Running && s.Controllable
	})
	s, _ := r.Get(key)
	if s.PaneID != ph.PaneID || s.Terminal != crabitty.Name || s.TmuxSession != ph.TmuxSession || !s.Spawned || s.PID <= 0 {
		t.Fatalf("session %+v", s)
	}
	if _, ok := r.Get(ph.Key); ok {
		t.Fatal("the placeholder outlived the session")
	}
	p, _ := crabPane(t, cb, s.PaneID)
	if !p.SizePinned || p.Width != 220 || p.Height != 60 {
		t.Fatalf("started size: %+v", p)
	}

	// The screen is followed: a subscriber gets it when it changes.
	scr, err := r.SubscribePane(ctx, key)
	if err != nil || !strings.Contains(strings.Join(scr.Lines, "\n"), "agent-ready") {
		t.Fatalf("first screen %v %v", scr, err)
	}
	r.pollPanes(ctx)
	waitFor(t, "the first followed screen", func() bool { return rec.saw(key, "agent-ready") })
	if err := r.SendText(ctx, key, "typed $(id) ; here", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the typed text on the followed screen", func() bool {
		r.pollPanes(ctx)
		return rec.saw(key, "typed $(id) ; here")
	})
	if err := r.SendKeys(ctx, key, []string{"C-u", "x", "Enter"}); err != nil {
		t.Fatal(err)
	}

	// A command runs in a tab of the agent's own session, which is never
	// taken for a session itself.
	run, err := r.RunCommand(ctx, key, "echo run-out; exec fakeagent 600", false, "dev")
	if err != nil {
		t.Fatal(err)
	}
	rp, ok := crabPane(t, cb, run.PaneID)
	if !ok || rp.SessionID != p.SessionID || rp.WindowName != runWindowPrefix+run.ID || rp.TabID == p.TabID {
		t.Fatalf("run pane %+v (listed %v), agent pane %+v", rp, ok, p)
	}
	waitFor(t, "the run's output", func() bool {
		for _, x := range r.Runs(key) {
			if strings.Contains(x.Tail, "run-out") {
				return true
			}
		}
		return false
	})
	r.scan(ctx)
	if got := r.Sessions(); len(got) != 1 || got[0].Key != key {
		t.Fatalf("sessions after a run started: %+v", got)
	}
	ts, err := r.Terminals(ctx)
	if err != nil || len(ts) != 1 || len(ts[0].Tabs) != 2 || ts[0].Terminal != crabitty.Name || !ts[0].StartedHere {
		t.Fatalf("terminals %+v %v", ts, err)
	}
	kinds := map[string]string{}
	for _, tab := range ts[0].Tabs {
		for _, tp := range tab.Panes {
			kinds[tp.PaneID] = tp.Kind
		}
	}
	if kinds[s.PaneID] != "agent" || kinds[run.PaneID] != "run" {
		t.Fatalf("pane kinds %v", kinds)
	}
	if err := r.DismissRun(ctx, key, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := crabPane(t, cb, run.PaneID); ok {
		t.Fatal("the dismissed run's tab is still open")
	}
	if _, ok := crabPane(t, cb, s.PaneID); !ok {
		t.Fatal("dismissing the run closed the agent's pane")
	}

	// Close: the pane goes, the session with its last pane, and the agent
	// has ended.
	id := proc.Identity(s.PID)
	if id == "" {
		t.Fatal("agent not running before the close")
	}
	if err := r.CloseSession(ctx, key, term.ScopePane); err != nil {
		t.Fatal(err)
	}
	if _, ok := crabPane(t, cb, s.PaneID); ok {
		t.Fatal("pane still open")
	}
	waitFor(t, "the agent to end", func() bool { return proc.Identity(s.PID) != id })
	waitFor(t, "the session to be marked exited", func() bool {
		r.scan(ctx)
		got, _ := r.Get(key)
		return !got.Running && got.PaneID == "" && got.Terminal == ""
	})
	// Nothing subscribed to is left: the follow stops.
	r.UnsubscribePane(key)
	r.pollPanes(ctx)
	r.follows.mu.Lock()
	n := len(r.follows.by)
	r.follows.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d follows still running", n)
	}
}

// A Crabitty pane the daemon started is kept after its agent ended, with
// its last screen, and closed once that was long enough ago.
func TestCrabittyDeadPaneIsReaped(t *testing.T) {
	r, cb, repo := crabittyFixture(t)
	ctx := context.Background()
	r.deadAfter = 300 * time.Millisecond
	ph, err := r.Spawn(ctx, SpawnRequest{Provider: "fake", Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	key := "fake:s1"
	waitFor(t, "the agent's session", func() bool {
		r.scan(ctx)
		s, ok := r.Get(key)
		return ok && s.Running
	})
	s, _ := r.Get(key)
	if err := syscall.Kill(s.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pane to be listed as dead", func() bool {
		p, ok := crabPane(t, cb, ph.PaneID)
		return ok && p.Dead
	})
	r.scan(ctx)
	if got, _ := r.Get(key); got.Running {
		t.Fatalf("session still running: %+v", got)
	}
	if _, ok := crabPane(t, cb, ph.PaneID); !ok {
		t.Fatal("the dead pane was closed at once")
	}
	waitFor(t, "the dead pane to be closed", func() bool {
		r.scan(ctx)
		_, ok := crabPane(t, cb, ph.PaneID)
		return !ok
	})
}

// Crabitty writes a row's styles as "ESC[0;<attributes>m" at the start of
// each run, "ESC[0m" back to the default and "ESC[m" at the end of the row,
// where tmux writes only what changed. These are rows as Crabitty captured
// them; the readers that go by style must take them as they take tmux's.
func TestScreenReadersTakeCrabittyStyles(t *testing.T) {
	// A queued message continues in its marker's style; a submitted prompt
	// does not.
	if !queuedStyle("\x1b[0;2m❯ queued text same style\x1b[m") {
		t.Error("a queued line was not taken for one")
	}
	if queuedStyle("\x1b[0;2m❯\x1b[0m \x1b[0;1msubmitted bold\x1b[m") {
		t.Error("a submitted prompt was taken for a queued line")
	}
	if !queuedStyle("❯ plain marker then \x1b[0;38;5;244mgrey\x1b[m") {
		t.Error("an unstyled marker line was not taken for a queued one")
	}
	// The highlighted option or tab is the run with a background or inverse.
	on := func(raw string) string {
		h := highlighted(raw)
		plain := []rune(stripANSI(raw))
		if len(h) != len(plain) {
			t.Fatalf("%q: %d flags for %d runes", raw, len(h), len(plain))
		}
		var b strings.Builder
		for i, r := range plain {
			if h[i] {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	for raw, want := range map[string]string{
		"  \x1b[0;7m 1. Option one \x1b[0m  2. Option two\x1b[m":       " 1. Option one ",
		"  \x1b[0;38;5;255;48;5;237m Tab A \x1b[0m  Tab B\x1b[m":       " Tab A ",
		"  \x1b[0;48;2;40;40;40m truecolor bg \x1b[0m after\x1b[m":     " truecolor bg ",
		"  \x1b[0;44m blue bg \x1b[0m default bg\x1b[m":                " blue bg ",
		"  \x1b[0;3;4munderline\x1b[0m \x1b[0;1;38;5;44mfg only\x1b[m": "",
		"hello-1652110\x1b[m": "",
	} {
		if got := on(raw); got != want {
			t.Errorf("highlighted(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := stripANSI("\x1b[0;1;38;2;255;0;0mbold red\x1b[m"); got != "bold red" {
		t.Errorf("stripANSI left %q", got)
	}
}
