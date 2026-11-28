package core

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// These tests run the registry over the Antigravity provider's screen reader
// with panes captured from the real CLI: what a provider reads off a screen
// must become a prompt on the phone, a mode and a status without the
// registry knowing the CLI.

// screenEnv is a registry whose tmux shows a chosen screen and records the
// keys it is sent.
type screenEnv struct {
	t    *testing.T
	r    *Registry
	dir  string
	repo string
	mu   sync.Mutex
	seen []string // attention notices, "kind key text"
}

func newScreenEnv(t *testing.T) *screenEnv {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home) // no real agent homes
	dir := t.TempDir()
	// capture-pane prints the file "screen"; send-keys is logged and, when
	// "next" exists, makes it the screen (a key that changes what is shown).
	script := "#!/bin/sh\n" +
		"d='" + dir + "'\n" +
		"case \"$1\" in\n" +
		"  capture-pane) cat \"$d/screen\";;\n" +
		"  display-message) printf '0\\t0\\t160\\t48\\t0\\n';;\n" +
		"  new-session) echo '%1';;\n" +
		"  send-keys) shift; echo \"$*\" >> \"$d/keys\"; if [ -f \"$d/next\" ]; then mv \"$d/next\" \"$d/screen\"; fi;;\n" +
		"esac\n"
	bin := filepath.Join(dir, "tmux")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	cfg.Workspaces = []string{ws}
	e := &screenEnv{t: t, dir: dir, repo: repo}
	e.r = New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.r.OnAttention(func(kind, key, text string) {
		e.mu.Lock()
		e.seen = append(e.seen, kind+" "+key+" "+text)
		e.mu.Unlock()
	})
	old := screenSettle
	screenSettle = 0
	t.Cleanup(func() { screenSettle = old })
	return e
}

// show makes name (a capture under the Antigravity provider's testdata) the
// screen; next, when given, is what the next key press turns it into.
func (e *screenEnv) show(name string, next ...string) {
	e.t.Helper()
	read := func(n string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "provider", "antigravity", "testdata", "screens", n+".txt"))
		if err != nil {
			e.t.Fatal(err)
		}
		return b
	}
	if err := os.WriteFile(filepath.Join(e.dir, "screen"), read(name), 0o644); err != nil {
		e.t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(e.dir, "next"))
	if len(next) > 0 {
		if err := os.WriteFile(filepath.Join(e.dir, "next"), read(next[0]), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
}

// keys returns the send-keys calls so far, one per line, and forgets them.
func (e *screenEnv) keys() string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "keys"))
	_ = os.Remove(filepath.Join(e.dir, "keys"))
	return strings.TrimSpace(string(b))
}

func (e *screenEnv) notices() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.seen...)
}

const agyKey = "antigravity:s1"

// session puts a controllable Antigravity session in the registry.
func (e *screenEnv) session(status string) {
	e.r.upsert(Session{Key: agyKey, ID: "s1", Provider: "antigravity", Running: true, Controllable: true, PaneID: "%1", Status: status, Title: "fix the bug", UpdatedAt: time.Now().Add(-time.Minute)})
}

func (e *screenEnv) scan() { e.r.scanScreens(context.Background()) }

func (e *screenEnv) get(key string) Session {
	e.t.Helper()
	s, ok := e.r.Get(key)
	if !ok {
		e.t.Fatalf("no session %s", key)
	}
	return s
}

func TestScreenReaderApprovalAllow(t *testing.T) {
	e := newScreenEnv(t)
	e.session(transcript.StatusBusy)
	e.show("approval_command", "working")
	e.scan()

	pend := e.r.Permissions().Pending()
	if len(pend) != 1 {
		t.Fatalf("pending = %+v", pend)
	}
	req := pend[0]
	if !req.Recovered || req.SessionKey != agyKey || req.ToolName != "Command" || req.Detail != "touch probe-a.txt" || req.Prompt != "Run this command?" || len(req.Options) != 4 || req.Options[3] != "No, cancel" {
		t.Fatalf("request = %+v", req)
	}
	if s := e.get(agyKey); s.Status != transcript.StatusWaitingPermission || s.PermissionMode != "default" {
		t.Fatalf("session = status %s mode %q", s.Status, s.PermissionMode)
	}
	// No hook announces an Antigravity prompt: reading it raises the notice,
	// once however often the screen is read.
	e.scan()
	if got := e.notices(); len(got) != 1 || got[0] != "permission "+agyKey+" Command" {
		t.Fatalf("notices = %q", got)
	}
	if again := e.r.Permissions().Pending(); len(again) != 1 || again[0].ID != req.ID {
		t.Fatalf("a second read changed the request: %+v", again)
	}

	if err := e.r.Permissions().AnswerAny(context.Background(), req.ID, "allow"); err != nil {
		t.Fatal(err)
	}
	// The option's own digit, which does not depend on the cursor.
	if got := e.keys(); got != "-t %1 -l -- 1" {
		t.Fatalf("keys = %q", got)
	}
	if n := len(e.r.Permissions().Pending()); n != 0 {
		t.Fatalf("%d requests after answering", n)
	}
	if s := e.get(agyKey); s.Status != transcript.StatusBusy {
		t.Fatalf("status after allow = %s", s.Status)
	}
}

func TestScreenReaderApprovalOptionAndDeny(t *testing.T) {
	e := newScreenEnv(t)
	e.session(transcript.StatusBusy)
	e.show("approval_command")
	e.scan()
	id := e.r.Permissions().Pending()[0].ID
	if err := e.r.Permissions().AnswerRecovered(context.Background(), id, 2); err != nil {
		t.Fatal(err)
	}
	if got := e.keys(); got != "-t %1 -l -- 3" {
		t.Fatalf("keys for option 3 = %q", got)
	}

	// Deny: the dialog has no plain "No", so it is dismissed with Esc, which
	// the CLI treats as declining.
	e.scan()
	id = e.r.Permissions().Pending()[0].ID
	if err := e.r.Permissions().AnswerAny(context.Background(), id, "deny"); err != nil {
		t.Fatal(err)
	}
	if got := e.keys(); got != "-t %1 Escape" {
		t.Fatalf("keys for deny = %q", got)
	}

	// The screen moved on since the phone saw the prompt: nothing is pressed.
	e.scan()
	id = e.r.Permissions().Pending()[0].ID
	e.show("question")
	if err := e.r.Permissions().AnswerRecovered(context.Background(), id, 0); err == nil {
		t.Fatal("answered a prompt that is no longer the one on screen")
	}
	if got := e.keys(); got != "" {
		t.Fatalf("keys pressed on a changed screen: %q", got)
	}
}

// A prompt answered at the keyboard: the request goes and the status is
// what the screen shows, at once.
func TestScreenReaderPromptClosedAtKeyboard(t *testing.T) {
	for _, c := range []struct{ after, want string }{
		{"working", transcript.StatusBusy},
		{"after_declined", transcript.StatusIdle},
	} {
		e := newScreenEnv(t)
		e.session(transcript.StatusBusy)
		e.show("question")
		e.scan()
		if pend := e.r.Permissions().Pending(); len(pend) != 1 || pend[0].ToolName != "Question" || pend[0].Options[1] != "Green" {
			t.Fatalf("question = %+v", pend)
		}
		e.show(c.after)
		e.scan()
		if n := len(e.r.Permissions().Pending()); n != 0 {
			t.Fatalf("%s: %d requests after the prompt closed", c.after, n)
		}
		if s := e.get(agyKey); s.Status != c.want {
			t.Fatalf("%s: status = %s, want %s", c.after, s.Status, c.want)
		}
	}
}

// A turn the user cancels ends without a hook. The screen shows the prompt
// again, and two reads that agree make the session ready; one read does
// not, since a hook and a capture can cross.
func TestScreenReaderStatus(t *testing.T) {
	e := newScreenEnv(t)
	e.session(transcript.StatusBusy)
	e.show("after_cancel")
	e.scan()
	if s := e.get(agyKey); s.Status != transcript.StatusBusy {
		t.Fatalf("status after one read = %s", s.Status)
	}
	e.scan()
	if s := e.get(agyKey); s.Status != transcript.StatusIdle {
		t.Fatalf("status after two reads = %s", s.Status)
	}
	// A background command keeps the session working though it sits at its
	// prompt.
	e.show("background_task")
	e.scan()
	e.scan()
	if s := e.get(agyKey); s.Status != transcript.StatusBusy {
		t.Fatalf("status with a background task = %s", s.Status)
	}
	// Text in the input box hides the hint: nothing is concluded.
	e.show("typed")
	e.scan()
	e.scan()
	if s := e.get(agyKey); s.Status != transcript.StatusBusy {
		t.Fatalf("status with an unreadable bar = %s", s.Status)
	}
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("a status read off the screen raised %q", got)
	}

	// A session that changed a moment ago is left to whatever changed it.
	screenSettle = time.Hour
	e.session(transcript.StatusBusy)
	e.show("after_cancel")
	e.scan()
	e.scan()
	if s := e.get(agyKey); s.Status != transcript.StatusBusy {
		t.Fatalf("status of a session that just changed = %s", s.Status)
	}
}

func TestScreenReaderModeSwitch(t *testing.T) {
	e := newScreenEnv(t)
	e.session(transcript.StatusIdle)
	e.show("mode_default")
	e.scan()
	if s := e.get(agyKey); s.PermissionMode != "default" {
		t.Fatalf("mode = %q", s.PermissionMode)
	}
	// One Shift+Tab takes the CLI from its default mode to accept-edits.
	e.show("mode_default", "mode_accept_edits")
	got, err := e.r.SetMode(context.Background(), agyKey, "accept-edits")
	if err != nil || got != "accept-edits" {
		t.Fatalf("SetMode = %q, %v", got, err)
	}
	if keys := e.keys(); keys != "-t %1 BTab" {
		t.Fatalf("keys = %q", keys)
	}
	if s := e.get(agyKey); s.PermissionMode != "accept-edits" {
		t.Fatalf("mode after the switch = %q", s.PermissionMode)
	}
	// Already there: nothing is pressed.
	if got, err := e.r.SetMode(context.Background(), agyKey, "accept-edits"); err != nil || got != "accept-edits" {
		t.Fatalf("SetMode to the current mode = %q, %v", got, err)
	}
	if keys := e.keys(); keys != "" {
		t.Fatalf("keys pressed for the current mode: %q", keys)
	}
	// Claude Code's spelling is not one of this CLI's modes.
	if _, err := e.r.SetMode(context.Background(), agyKey, "acceptEdits"); err == nil || !strings.Contains(err.Error(), "unknown permission mode") {
		t.Fatalf("SetMode with another CLI's mode name: %v", err)
	}
	// Not while a prompt is open: Tab means something else there.
	e.show("approval_command")
	e.scan()
	if _, err := e.r.SetMode(context.Background(), agyKey, "plan"); err == nil {
		t.Fatal("mode changed with a prompt open")
	}
}

// Started from the app in a folder the CLI has not seen: the trust check
// reaches the phone on the placeholder, and the placeholder stays for as
// long as the CLI runs, because this CLI has no session until its first
// prompt.
func TestScreenReaderSpawnedPlaceholder(t *testing.T) {
	e := newScreenEnv(t)
	ph, err := e.r.Spawn(context.Background(), SpawnRequest{Provider: "antigravity", Dir: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	e.show("trust", "idle_auto")
	e.scan()
	pend := e.r.Permissions().Pending()
	if len(pend) != 1 || pend[0].SessionKey != ph.Key || pend[0].ToolName != "Trust this folder" || pend[0].Options[0] != "Yes, I trust this folder" {
		t.Fatalf("pending = %+v", pend)
	}
	if err := e.r.Permissions().AnswerAny(context.Background(), pend[0].ID, "allow"); err != nil {
		t.Fatal(err)
	}
	if got := e.keys(); got != "-t %1 Enter" {
		t.Fatalf("keys = %q", got)
	}
	// Now at its prompt, waiting for the first message.
	e.scan()
	e.scan()
	s := e.get(ph.Key)
	if !s.Pending || s.Status != transcript.StatusIdle || s.Title != "New Antigravity session" || s.PermissionMode != "default" {
		t.Fatalf("placeholder = %+v", s)
	}

	// Long after the start it is still there while the pane runs the CLI…
	s.StartedAt = time.Now().Add(-10 * time.Minute)
	e.r.upsert(s)
	panes := []tmux.Pane{{PaneID: "%1", PID: 4194000, SessionName: ph.TmuxSession, WindowName: "main", Path: e.repo}}
	e.r.scanWith(context.Background(), map[int]tmux.Process{4194000: {PID: 4194000, PPID: 1, Name: "agy", Args: "agy"}}, panes)
	if _, ok := e.r.Get(ph.Key); !ok {
		t.Fatal("the placeholder was dropped while its CLI still runs")
	}
	// …and goes once the CLI has.
	e.r.scanWith(context.Background(), map[int]tmux.Process{4194000: {PID: 4194000, PPID: 1, Name: "fish", Args: "fish"}}, panes)
	if _, ok := e.r.Get(ph.Key); ok {
		t.Fatal("the placeholder outlived its CLI")
	}
}
