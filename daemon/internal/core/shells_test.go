package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

var pinFixtureTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// `claude agents --json` says busy for a session whose turn is over while a
// background shell command it started is still alive. Claude Code's own file
// for the process says "shell" then, and the session reads as idle with the
// number of commands the terminal shows, never as working.
func TestLiveScanParkedOnShells(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home := pinHome(t)
	pinFixtures(t, home, pinFixtureTime)
	claudePID := standIn(t, "")
	r := pinRegistry(t)
	r.cfg.Claude.Binary = fakeClaude(t, fmt.Sprintf(
		`[{"pid":%d,"cwd":%q,"kind":"interactive","startedAt":1767323045000,"sessionId":%q,"name":"fix-login","status":"busy"}]`,
		claudePID, pinCwd, pinClaudeID))
	procs := map[int]proc.Process{
		900001:    {PID: 900001, PPID: 1, Name: "fish", Args: "fish"},
		claudePID: {PID: claudePID, PPID: 900001, Name: "claude", Args: "claude"},
	}
	panes := []term.Pane{{PaneID: "%1", PID: 900001, SessionName: "work", WindowName: "main", Path: pinCwd}}
	key := "claude:" + pinClaudeID
	file := filepath.Join(home, ".claude", "sessions", fmt.Sprint(claudePID)+".json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	state := func(sessionID, status string) {
		t.Helper()
		b := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"status":%q,"version":"2.1.335"}`, claudePID, sessionID, status)
		if err := os.WriteFile(file, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() Session {
		t.Helper()
		r.scanWith(context.Background(), procs, panes)
		s, ok := r.Get(key)
		if !ok {
			t.Fatal("session not found")
		}
		return s
	}

	// No file: the list is all there is.
	if s := scan(); s.Status != transcript.StatusBusy || s.Shells != 0 {
		t.Fatalf("no file: status %s shells %d", s.Status, s.Shells)
	}
	// A file of another session (the pid was reused) says nothing.
	state("some-other-session", "shell")
	if s := scan(); s.Status != transcript.StatusBusy || s.Shells != 0 {
		t.Fatalf("file of another session: status %s shells %d", s.Status, s.Shells)
	}
	// Parked on shell commands: idle, some, number not read yet.
	state(pinClaudeID, "shell")
	if s := scan(); s.Status != transcript.StatusIdle || s.Shells != -1 {
		t.Fatalf("shell: status %s shells %d", s.Status, s.Shells)
	}
	// The terminal's bar gives the number, and it survives the next scan.
	foot := []string{"✻ Churned for 55s · done 9:40 PM · 2 shells still running", "────", "❯ ", "────", "  ⏵⏵ auto mode on · 2 shells · ↓ to manage"}
	r.readScreen(key, &term.Screen{Lines: foot}, false)
	if s, _ := r.Get(key); s.Status != transcript.StatusIdle || s.Shells != 2 {
		t.Fatalf("after the bar: status %s shells %d", s.Status, s.Shells)
	}
	if s := scan(); s.Status != transcript.StatusIdle || s.Shells != 2 {
		t.Fatalf("next scan: status %s shells %d", s.Status, s.Shells)
	}
	// One ended.
	foot[len(foot)-1] = "  ⏵⏵ auto mode on · 1 shell"
	r.readScreen(key, &term.Screen{Lines: foot}, false)
	if s, _ := r.Get(key); s.Shells != 1 {
		t.Fatalf("one left: shells %d", s.Shells)
	}
	// A prompt from a hook: working, and the note goes.
	r.SetStatusVia(key, transcript.StatusBusy, "hook UserPromptSubmit")
	if s, _ := r.Get(key); s.Status != transcript.StatusBusy || s.Shells != 0 {
		t.Fatalf("after a prompt: status %s shells %d", s.Status, s.Shells)
	}
	// A turn in progress: the file says busy as the list does.
	state(pinClaudeID, "busy")
	if s := scan(); s.Status != transcript.StatusBusy || s.Shells != 0 {
		t.Fatalf("busy: status %s shells %d", s.Status, s.Shells)
	}
	// The turn ends with the command still alive, then the command ends.
	state(pinClaudeID, "shell")
	if s := scan(); s.Status != transcript.StatusIdle || s.Shells != 1 {
		t.Fatalf("parked again: status %s shells %d", s.Status, s.Shells)
	}
	r.cfg.Claude.Binary = fakeClaude(t, fmt.Sprintf(
		`[{"pid":%d,"cwd":%q,"kind":"interactive","startedAt":1767323045000,"sessionId":%q,"name":"fix-login","status":"idle"}]`,
		claudePID, pinCwd, pinClaudeID))
	state(pinClaudeID, "idle")
	if s := scan(); s.Status != transcript.StatusIdle || s.Shells != 0 {
		t.Fatalf("idle: status %s shells %d", s.Status, s.Shells)
	}
}

// A turn that ends with a background shell command pending reads as idle at
// once, but its done notice still waits for the command: the agent usually
// wakes when it reports, and the one notice of the wait must not be spent
// before that.
func TestParkedOnShellHoldsTheNoticeNotTheStatus(t *testing.T) {
	r := pinRegistry(t)
	var mu sync.Mutex
	var kinds []string
	r.OnAttention(func(kind, key, text string) { mu.Lock(); kinds = append(kinds, kind); mu.Unlock() })
	r.gate.delay, r.gate.quiet = 10*time.Millisecond, 10*time.Millisecond
	got := func() int { mu.Lock(); defer mu.Unlock(); return len(kinds) }
	key := "claude:s1"
	r.upsert(Session{Key: key, ID: "s1", Provider: "claude", Running: true, Status: transcript.StatusBusy, PendingTasks: 1})
	r.SetStatusVia(key, transcript.StatusIdle, "hook Stop")
	r.gate.Stop(key, "t")
	if s, _ := r.Get(key); s.Status != transcript.StatusIdle {
		t.Fatalf("status %s, want idle", s.Status)
	}
	time.Sleep(50 * time.Millisecond)
	r.gate.Tick()
	if n := got(); n != 0 {
		t.Fatalf("%d notices while the command is pending", n)
	}
	// The command reported, or grew too old to wait for.
	s, _ := r.Get(key)
	s.PendingTasks = 0
	r.upsert(s)
	r.gate.Tick()
	time.Sleep(30 * time.Millisecond)
	r.gate.Tick()
	if n := got(); n != 1 || kinds[0] != "done" {
		t.Fatalf("notices %v, want one done", kinds)
	}
}

// Should the list itself say "shell" one day, it means the same.
func TestLiveScanListSaysShell(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home := pinHome(t)
	pinFixtures(t, home, pinFixtureTime)
	claudePID := standIn(t, "")
	r := pinRegistry(t)
	r.cfg.Claude.Binary = fakeClaude(t, fmt.Sprintf(
		`[{"pid":%d,"cwd":%q,"kind":"interactive","startedAt":1767323045000,"sessionId":%q,"name":"fix-login","status":"shell"}]`,
		claudePID, pinCwd, pinClaudeID))
	procs := map[int]proc.Process{claudePID: {PID: claudePID, PPID: 1, Name: "claude", Args: "claude"}}
	r.scanWith(context.Background(), procs, nil)
	s, ok := r.Get("claude:" + pinClaudeID)
	if !ok || s.Status != transcript.StatusIdle || s.Shells != -1 {
		t.Fatalf("status %s shells %d (found %v)", s.Status, s.Shells, ok)
	}
}
