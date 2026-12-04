package core

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// closeFixture is a registry on a private tmux server.
func closeFixture(t *testing.T) (*Registry, *tmux.Client) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	sock := "porthole-test-" + strings.ReplaceAll(t.Name(), "/", "-")
	tm := tmux.NewPrivateClient("tmux", sock)
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", sock, "kill-server").Run() })
	r := newRunRegistry(tm, filepath.Join(t.TempDir(), "runs"))
	r.closeGrace = 150 * time.Millisecond
	return r, tm
}

func paneOf(t *testing.T, tm *tmux.Client, id string) term.Pane {
	t.Helper()
	panes, err := tm.ListPanes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p, ok := findPane(panes, id)
	if !ok {
		t.Fatalf("pane %s not listed: %+v", id, panes)
	}
	return p
}

func listed(tm *tmux.Client, id string) bool {
	panes, _ := tm.ListPanes(context.Background())
	_, ok := findPane(panes, id)
	return ok
}

// agentIn upserts a running session whose agent is the pane's own program.
func agentIn(r *Registry, key string, p term.Pane) {
	r.upsert(Session{Key: key, ID: strings.TrimPrefix(key, "claude:"), Provider: "claude", Running: true, Controllable: true, PaneID: p.PaneID, PID: p.PID, TmuxSession: p.SessionName, Terminal: p.Backend, Status: transcript.StatusIdle})
}

// Closing an agent session's pane takes that pane and leaves its
// neighbours, and an agent that ignores the terminal's hang-up, and then
// the request to end, is ended all the same.
func TestCloseSessionPane(t *testing.T) {
	r, tm := closeFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	stubborn := []string{"sh", "-c", `trap "" HUP TERM; while :; do sleep 0.1; done`}
	pane, err := tm.NewSession(ctx, "work", "", dir, stubborn)
	if err != nil {
		t.Fatal(err)
	}
	other, err := tm.NewTab(ctx, "work", "other", dir, []string{"sh", "-c", "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	p := paneOf(t, tm, pane)
	agentIn(r, "claude:a", p)
	id := proc.Identity(p.PID)
	if id == "" {
		t.Fatal("agent not running")
	}
	if err := r.CloseSession(ctx, "claude:a", "window"); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if err := r.CloseSession(ctx, "claude:a", term.ScopePane); err != nil {
		t.Fatal(err)
	}
	if listed(tm, pane) || !listed(tm, other) {
		t.Fatal("close took the wrong panes")
	}
	waitFor(t, "the agent to be ended", func() bool { return proc.Identity(p.PID) != id })
	if err := r.CloseSession(ctx, "claude:a", term.ScopePane); err == nil {
		t.Fatal("closing a pane that is gone succeeded")
	}
}

// A session whose pane no longer holds its agent is not closed: the pane id
// may name something else now.
func TestCloseSessionRefusesAChangedPane(t *testing.T) {
	r, tm := closeFixture(t)
	ctx := context.Background()
	pane, err := tm.NewSession(ctx, "work", "", t.TempDir(), []string{"sh", "-c", "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	p := paneOf(t, tm, pane)
	// The registry believes the agent is a process no pane holds.
	stale := p
	stale.PID = 1
	agentIn(r, "claude:a", stale)
	if err := r.CloseSession(ctx, "claude:a", term.ScopeSession); !errors.Is(err, ErrTerminalChanged) {
		t.Fatalf("err = %v", err)
	}
	if !listed(tm, pane) {
		t.Fatal("a pane that changed hands was closed")
	}
	// A session that is not running, or has no pane, has nothing to close.
	r.upsert(Session{Key: "claude:b", Provider: "claude", Running: true})
	if err := r.CloseSession(ctx, "claude:b", term.ScopePane); err == nil {
		t.Fatal("closed a session without a pane")
	}
	if err := r.CloseSession(ctx, "claude:none", term.ScopePane); err == nil {
		t.Fatal("closed an unknown session")
	}
}

// Closing at tab and session scope takes exactly those panes, and a session
// whose name only starts the same stays.
func TestCloseSessionTabAndSession(t *testing.T) {
	r, tm := closeFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	sleep := []string{"sh", "-c", "sleep 30"}
	first, _ := tm.NewSession(ctx, "s1", "", dir, sleep)
	near, _ := tm.NewSession(ctx, "s10", "", dir, sleep)
	tab, err := tm.NewTab(ctx, "s1", "two", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	agentIn(r, "claude:t", paneOf(t, tm, tab))
	if err := r.CloseSession(ctx, "claude:t", term.ScopeTab); err != nil {
		t.Fatal(err)
	}
	if listed(tm, tab) || !listed(tm, first) || !listed(tm, near) {
		t.Fatal("tab close took the wrong panes")
	}
	agentIn(r, "claude:f", paneOf(t, tm, first))
	if err := r.CloseSession(ctx, "claude:f", term.ScopeSession); err != nil {
		t.Fatal(err)
	}
	if listed(tm, first) || !listed(tm, near) {
		t.Fatal("session close took the wrong session")
	}
}

// The terminal list shows every session with what the daemon knows of each
// pane, and a close needs the token that was listed.
func TestTerminalsAndCloseTerminal(t *testing.T) {
	r, tm := closeFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	sleep := []string{"sh", "-c", "sleep 30"}
	agent, _ := tm.NewSession(ctx, "ph-claude-0123abcd", "", dir, sleep)
	shell, _ := tm.NewSession(ctx, "mine", "", dir, sleep)
	usage, err := tm.NewSession(ctx, usageWindowPrefix+"x", usageWindowPrefix+"x", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	agentIn(r, "claude:a", paneOf(t, tm, agent))
	run, err := r.RunCommand(ctx, "claude:a", "sleep 30", false, "dev")
	if err != nil {
		t.Fatal(err)
	}

	ts, err := r.Terminals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPane := map[string]TermPane{}
	started := map[string]bool{}
	for _, s := range ts {
		if s.Terminal != tmux.Name {
			t.Fatalf("terminal %q", s.Terminal)
		}
		started[s.Name] = s.StartedHere
		for _, tab := range s.Tabs {
			for _, p := range tab.Panes {
				byPane[p.PaneID] = p
			}
		}
	}
	if len(ts) != 3 || len(byPane) != 4 {
		t.Fatalf("listed %d sessions, %d panes: %+v", len(ts), len(byPane), ts)
	}
	if !started["ph-claude-0123abcd"] || started["mine"] || started[usageWindowPrefix+"x"] {
		t.Fatalf("started here: %v", started)
	}
	if p := byPane[agent]; p.Kind != "agent" || p.SessionKey != "claude:a" || p.Token == "" || p.PID == 0 {
		t.Fatalf("agent pane %+v", p)
	}
	if p := byPane[run.PaneID]; p.Kind != "run" || p.RunID != run.ID || p.SessionKey != "claude:a" {
		t.Fatalf("run pane %+v", p)
	}
	if p := byPane[shell]; p.Kind != "" || p.SessionKey != "" {
		t.Fatalf("plain pane %+v", p)
	}
	if p := byPane[usage]; p.Kind != "usage" {
		t.Fatalf("usage pane %+v", p)
	}

	// No token, or one from another pane, closes nothing.
	for _, tok := range []string{"", byPane[agent].Token} {
		if err := r.CloseTerminal(ctx, shell, tok, term.ScopeSession); !errors.Is(err, ErrTerminalChanged) {
			t.Fatalf("token %q: %v", tok, err)
		}
	}
	if err := r.CloseTerminal(ctx, "mine", byPane[shell].Token, term.ScopePane); err == nil {
		t.Fatal("a name was taken for a pane id")
	}
	// The daemon's own usage read is not closable.
	if err := r.CloseTerminal(ctx, usage, byPane[usage].Token, term.ScopeSession); err == nil || !listed(tm, usage) {
		t.Fatalf("usage pane closed: %v", err)
	}
	// A run's window goes as a dismissed run does.
	if err := r.CloseTerminal(ctx, run.PaneID, byPane[run.PaneID].Token, term.ScopePane); err != nil {
		t.Fatal(err)
	}
	if listed(tm, run.PaneID) || len(r.Runs("claude:a")) != 0 {
		t.Fatal("run window still there, or the run still listed")
	}
	if err := r.CloseTerminal(ctx, shell, byPane[shell].Token, term.ScopeSession); err != nil {
		t.Fatal(err)
	}
	if listed(tm, shell) || !listed(tm, agent) {
		t.Fatal("terminal close took the wrong session")
	}
	// The same token again: the pane is gone.
	if err := r.CloseTerminal(ctx, shell, byPane[shell].Token, term.ScopeSession); !errors.Is(err, ErrTerminalChanged) {
		t.Fatalf("second close: %v", err)
	}
}

// A pane the daemon started is closed once its agent has been ended long
// enough; a dead pane of anyone else's session is never touched.
func TestReapDeadClosesOnlyWhatTheDaemonStarted(t *testing.T) {
	r, tm := closeFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	r.deadAfter = 300 * time.Millisecond
	// The programs live long enough for tmux to be told to keep their panes:
	// one that ends at once is gone before that.
	ours, err := tm.NewSession(ctx, "ph-claude-89abcdef", "", dir, []string{"sh", "-c", "sleep 0.5; exit 3"})
	if err != nil {
		t.Fatal(err)
	}
	// NewTab keeps a finished program's window, as NewSession does.
	if _, err := tm.NewSession(ctx, "theirs", "", dir, []string{"sh", "-c", "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	theirs, err := tm.NewTab(ctx, "theirs", "done", dir, []string{"sh", "-c", "sleep 0.5"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both programs to end", func() bool {
		panes, _ := tm.ListPanes(ctx)
		a, okA := findPane(panes, ours)
		b, okB := findPane(panes, theirs)
		return okA && okB && a.Dead && b.Dead
	})
	reap := func() {
		panes, _ := tm.ListPanes(ctx)
		r.reapDead(ctx, panes)
	}
	reap()
	if !listed(tm, ours) {
		t.Fatal("closed before its time")
	}
	time.Sleep(350 * time.Millisecond)
	reap()
	if listed(tm, ours) {
		t.Fatal("the daemon's own dead pane was kept")
	}
	if !listed(tm, theirs) {
		t.Fatal("someone else's dead pane was closed")
	}
	r.mu.RLock()
	n := len(r.deadSince)
	r.mu.RUnlock()
	if n != 0 {
		t.Fatalf("%d panes still tracked", n)
	}
}

func TestStartedHere(t *testing.T) {
	r, _ := closeFixture(t)
	for name, want := range map[string]bool{
		"ph-claude-0123abcd":   true,
		"ph-codex-ffffffff":    true,
		"ph-claude-0123abc":    false, // seven digits: porthole wrap's pid form
		"ph-claude-0123ABCD":   false,
		"ph-run-0123abcd":      false,
		"ph-usage-antigravity": false,
		"xph-claude-0123abcd":  false,
		"ph-claude-0123abcd2":  false,
		"default-1":            false,
	} {
		if got := r.startedHere(name); got != want {
			t.Errorf("startedHere(%q) = %v", name, got)
		}
	}
}

func TestCleanText(t *testing.T) {
	if got := cleanText("a\x1b[31mb‮c\x00\n", 10); got != "a[31mbc" {
		t.Fatalf("%q", got)
	}
	if got := cleanText("abcdef", 3); got != "abc…" {
		t.Fatalf("%q", got)
	}
}
