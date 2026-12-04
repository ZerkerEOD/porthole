package core

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// These tests pin what the registry reports for Claude Code and Codex
// sessions: the session cards built from history and from a live scan, and
// the event stream of each transcript. They compare against golden files, so
// a change in how either provider is wired shows up as a diff.
//
// Regenerate with: go test ./internal/core -run TestPin -update

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

const (
	pinClaudeID = "11111111-2222-3333-4444-555555555555"
	pinCodexID  = "019e0738-fdee-7f73-8499-2f32eb007778"
	pinCwd      = "/home/me/proj"
)

// pinHome points HOME at an empty directory and clears the variables that
// move the provider homes, so discovery sees only what the test puts there.
func pinHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	return home
}

// pinFixtures copies the parser fixtures into the provider homes under
// home and returns the two transcript paths. mtime is applied to both.
func pinFixtures(t *testing.T, home string, mtime time.Time) (claudePath, codexPath string) {
	t.Helper()
	claudePath = filepath.Join(home, ".claude", "projects", "-home-me-proj", pinClaudeID+".jsonl")
	codexPath = filepath.Join(home, ".codex", "sessions", "2026", "05", "08", "rollout-2026-05-08T10-53-56-"+pinCodexID+".jsonl")
	for dst, src := range map[string]string{
		claudePath: filepath.Join("..", "provider", "claude", "testdata", "session.jsonl"),
		codexPath:  filepath.Join("..", "provider", "codex", "testdata", "rollout.jsonl"),
	} {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dst, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return claudePath, codexPath
}

func pinRegistry(t *testing.T) *Registry {
	t.Helper()
	bin, _ := fakeTmux(t)
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	return New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// pinView is a session as the golden files record it: the wire form plus
// the fields kept off the wire, with machine-dependent values replaced.
type pinView struct {
	Session
	Transcript   string `json:"transcript"`
	PendingTasks int    `json:"pending_tasks,omitempty"`
}

// recent stands in for any time close to the test run.
var recent = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func pinTime(v time.Time, since time.Time) time.Time {
	if v.IsZero() {
		return v
	}
	if v.After(since.Add(-time.Hour)) {
		return recent
	}
	return v.UTC()
}

// pinSessions renders the registry's sessions for a golden file. pids maps
// real process ids to stable labels.
func pinSessions(t *testing.T, r *Registry, home string, since time.Time, pids map[int]int) []byte {
	t.Helper()
	var views []pinView
	for _, s := range r.Sessions() {
		s.StartedAt, s.UpdatedAt = pinTime(s.StartedAt, since), pinTime(s.UpdatedAt, since)
		if s.LastDenied != nil {
			d := *s.LastDenied
			d.At = pinTime(d.At, since)
			s.LastDenied = &d
		}
		if label, ok := pids[s.PID]; ok {
			s.PID = label
		}
		s.Profile = strings.Replace(s.Profile, home, "$HOME", 1)
		views = append(views, pinView{Session: s, Transcript: strings.Replace(s.TranscriptPath, home, "$HOME", 1), PendingTasks: s.PendingTasks})
	}
	b, err := json.MarshalIndent(views, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s differs.\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// History: both providers' transcripts become exited session cards.
func TestPinHistoryIndex(t *testing.T) {
	home := pinHome(t)
	pinFixtures(t, home, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	r := pinRegistry(t)
	r.discoverProfiles(nil)
	r.indexHistory()
	checkGolden(t, "pin_history.golden.json", pinSessions(t, r, home, time.Now(), nil))
}

// Subscribing to a session of either provider yields that provider's event
// stream, and for Claude also fills in the card's usage.
func TestPinSubscribeEvents(t *testing.T) {
	home := pinHome(t)
	pinFixtures(t, home, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	r := pinRegistry(t)
	r.discoverProfiles(nil)
	r.indexHistory()
	type stream struct {
		Key    string             `json:"key"`
		More   bool               `json:"more"`
		Events []transcript.Event `json:"events"`
	}
	var out []stream
	for _, key := range []string{"claude:" + pinClaudeID, "codex:" + pinCodexID} {
		evs, more, err := r.Subscribe(key, 0, 500)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		out = append(out, stream{Key: key, More: more, Events: evs})
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "pin_events.golden.json", append(b, '\n'))
	checkGolden(t, "pin_history_opened.golden.json", pinSessions(t, r, home, time.Now(), nil))
}

// standIn starts a process that stands in for a CLI: it does nothing, has a
// known environment, and holds stdin open on the given file (if any).
func standIn(t *testing.T, stdin string) int {
	t.Helper()
	cmd := exec.Command("sleep", "120")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.Dir = "/"
	if stdin != "" {
		f, err := os.Open(stdin)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		cmd.Stdin = f
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd.Process.Pid
}

// fakeClaude writes a stand-in claude binary whose `agents --json` prints
// the given JSON.
func fakeClaude(t *testing.T, agentsJSON string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat <<'EOF'\n" + agentsJSON + "\nEOF\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// Live scan: a Claude session reported by `claude agents`, and a Codex
// session found through the rollout file its process holds open; then both
// processes gone.
func TestPinLiveScan(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	since := time.Now()
	home := pinHome(t)
	_, codexPath := pinFixtures(t, home, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	claudePID, codexPID := standIn(t, ""), standIn(t, codexPath)
	r := pinRegistry(t)
	r.cfg.Claude.Binary = fakeClaude(t, fmt.Sprintf(
		`[{"pid":%d,"cwd":%q,"kind":"interactive","startedAt":1767323045000,"sessionId":%q,"name":"fix-login","status":"busy"},`+
			`{"pid":4000001,"cwd":"/x","kind":"background","startedAt":0,"sessionId":"","name":"no id yet","status":"idle"}]`,
		claudePID, pinCwd, pinClaudeID))
	procs := map[int]proc.Process{
		900001:    {PID: 900001, PPID: 1, Name: "fish", Args: "fish"},
		900002:    {PID: 900002, PPID: 1, Name: "fish", Args: "fish"},
		claudePID: {PID: claudePID, PPID: 900001, Name: "claude", Args: "claude"},
		codexPID:  {PID: codexPID, PPID: 900002, Name: "codex", Args: "codex"},
	}
	panes := []term.Pane{
		{PaneID: "%1", PID: 900001, SessionName: "work", WindowName: "main", Path: pinCwd},
		{PaneID: "%2", PID: 900002, SessionName: "ph-codex-1", WindowName: "main", Path: pinCwd},
	}
	labels := map[int]int{claudePID: 101, codexPID: 202}
	r.scanWith(context.Background(), procs, panes)
	checkGolden(t, "pin_live.golden.json", pinSessions(t, r, home, since, labels))

	// A second scan of the same state changes nothing.
	r.scanWith(context.Background(), procs, panes)
	checkGolden(t, "pin_live.golden.json", pinSessions(t, r, home, since, labels))

	// Claude Code no longer lists the session and neither process is left.
	r.cfg.Claude.Binary = fakeClaude(t, `[]`)
	r.scanWith(context.Background(), map[int]proc.Process{}, nil)
	checkGolden(t, "pin_live_gone.golden.json", pinSessions(t, r, home, since, labels))
}

// A Claude process that `claude agents` does not list is matched to the
// newest transcript of its working directory written since it started.
func TestPinLiveScanClaudeFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	since := time.Now()
	home := pinHome(t)
	claudePID := standIn(t, "")
	pinFixtures(t, home, time.Now())
	r := pinRegistry(t)
	r.cfg.Claude.Binary = fakeClaude(t, `[]`)
	procs := map[int]proc.Process{
		900001:    {PID: 900001, PPID: 1, Name: "fish", Args: "fish"},
		claudePID: {PID: claudePID, PPID: 900001, Name: "node", Args: "node /usr/lib/node_modules/@anthropic-ai/claude-code/bin/claude --resume x"},
	}
	panes := []term.Pane{{PaneID: "%1", PID: 900001, SessionName: "work", WindowName: "main", Path: pinCwd}}
	r.scanWith(context.Background(), procs, panes)
	checkGolden(t, "pin_live_fallback.golden.json", pinSessions(t, r, home, since, map[int]int{claudePID: 101}))
}

// A disabled provider is neither scanned nor mapped to panes.
func TestPinLiveScanDisabled(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home := pinHome(t)
	_, codexPath := pinFixtures(t, home, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	claudePID, codexPID := standIn(t, ""), standIn(t, codexPath)
	r := pinRegistry(t)
	off := false
	r.cfg.Claude.Enabled, r.cfg.Codex.Enabled = &off, &off
	r.cfg.Claude.Binary = fakeClaude(t, fmt.Sprintf(`[{"pid":%d,"cwd":%q,"kind":"interactive","sessionId":%q,"status":"busy"}]`, claudePID, pinCwd, pinClaudeID))
	procs := map[int]proc.Process{
		claudePID: {PID: claudePID, PPID: 1, Name: "claude", Args: "claude"},
		codexPID:  {PID: codexPID, PPID: 1, Name: "codex", Args: "codex"},
	}
	r.scanWith(context.Background(), procs, nil)
	if n := len(r.Sessions()); n != 0 {
		t.Fatalf("%d sessions with both providers disabled", n)
	}
}

// Codex has no prompt hook, so its transcript turning busy starts a new
// wait for notices; a Claude session turning busy does not.
func TestPinBusyResetsNoticeGateForCodexOnly(t *testing.T) {
	for prov, wantReset := range map[string]bool{"codex": true, "claude": false} {
		r := pinRegistry(t)
		key := prov + ":s1"
		r.upsert(Session{Key: key, ID: "s1", Provider: prov, Running: true, Status: transcript.StatusIdle})
		r.gate.Input(key, "waiting")
		r.upsert(Session{Key: key, ID: "s1", Provider: prov, Running: true, Status: transcript.StatusBusy})
		r.gate.mu.Lock()
		reset := !r.gate.waits[key].input
		r.gate.mu.Unlock()
		if reset != wantReset {
			t.Errorf("%s: gate reset = %v, want %v", prov, reset, wantReset)
		}
	}
}

// Session-level controls that only Claude sessions have.
func TestPinClaudeOnlyControls(t *testing.T) {
	r := pinRegistry(t)
	for _, prov := range []string{"claude", "codex"} {
		r.upsert(Session{Key: prov + ":s1", ID: "s1", Provider: prov, Running: true, Controllable: true, PaneID: "%1", Status: transcript.StatusIdle})
	}
	r.SetQueued("claude:s1", []string{"next"})
	r.SetQueued("codex:s1", []string{"next"})
	if s, _ := r.Get("claude:s1"); len(s.Queued) != 1 {
		t.Errorf("claude queue = %v", s.Queued)
	}
	if s, _ := r.Get("codex:s1"); len(s.Queued) != 0 {
		t.Errorf("codex queue = %v", s.Queued)
	}
	if _, err := r.SetMode(context.Background(), "codex:s1", ModePlan); err == nil {
		t.Error("codex accepted a permission mode")
	}
	if _, err := r.agentPath("codex:s1", "abc"); err == nil {
		t.Error("codex session has subagents")
	}
}
