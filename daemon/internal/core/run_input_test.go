package core

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// syncBuf is a log buffer that goroutines may write to at once.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// loggedTmux is a tmux that writes the arguments of every call to a file,
// as the process table shows them to any user while the call runs.
func loggedTmux(t *testing.T) (bin, calls string) {
	t.Helper()
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	bin, calls = filepath.Join(dir, "tmux"), filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + calls + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, calls
}

func runInputRegistry(t *testing.T, sock string) (r *Registry, rec *runRec, log *syncBuf, calls, key string) {
	t.Helper()
	bin, calls := loggedTmux(t)
	tm := tmux.NewPrivateClient(bin, sock)
	ctx := context.Background()
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", sock, "kill-server").Run() })
	work := t.TempDir()
	pane, err := tm.NewSession(ctx, "ri1", "", work, []string{"sh", "-c", "cat > /dev/null"})
	if err != nil {
		t.Fatal(err)
	}
	log = &syncBuf{}
	r = New(config.Default(), slog.New(slog.NewTextHandler(log, nil)))
	r.tm = term.NewMux(tm)
	r.runDir = filepath.Join(t.TempDir(), "runs")
	r.runPoll = 50 * time.Millisecond
	rec = &runRec{}
	r.AddListener(rec)
	key = "claude:abc"
	r.upsert(Session{Key: key, ID: "abc", Provider: "claude", Running: true, Controllable: true, PaneID: pane, TmuxSession: "ri1", Cwd: work, Status: transcript.StatusIdle})
	return r, rec, log, calls, key
}

// until waits for the run's latest state to satisfy ok.
func until(t *testing.T, rec *runRec, what string, ok func(Run) bool) Run {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := rec.last()
		if ok(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never came: %+v", what, got)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// A command that asks for a password in its window: the card learns that
// it waits, the password is typed only while it does, and nothing keeps or
// shows it: not the log of the daemon, not the saved output, not the
// arguments of any process.
func TestRunSecretEndToEnd(t *testing.T) {
	r, rec, log, calls, key := runInputRegistry(t, "porthole-test-run-secret")
	ctx := context.Background()
	const secret = "Tr0ub4dor&3 $(id) ;x"
	cmd := `sleep 1; stty -echo; IFS= read -r x; stty echo; echo "len=${#x}"; IFS= read -r y; echo "second=$y"`
	run, err := r.RunCommand(ctx, key, cmd, false, "dev1")
	if err != nil {
		t.Fatal(err)
	}
	// Not waiting for a hidden line yet: refused, and nothing typed.
	if err := r.RunSecret(ctx, key, run.ID, secret); !errors.Is(err, ErrNotHidden) {
		t.Fatalf("typed before the command asked: %v", err)
	}
	until(t, rec, "the wait for a password", func(g Run) bool { return g.Wants == WantsSecret })
	for _, bad := range []string{"", "two\nlines", strings.Repeat("x", term.MaxSecret+1), "tab\there"} {
		if err := r.RunSecret(ctx, key, run.ID, bad); err == nil || errors.Is(err, ErrNotHidden) {
			t.Fatalf("%q taken as a secret: %v", bad, err)
		}
	}
	if err := r.RunSecret(ctx, key, run.ID, secret); err != nil {
		t.Fatal(err)
	}
	got := until(t, rec, "the command's answer", func(g Run) bool { return strings.Contains(g.Tail, "len=") && g.Wants == "" })
	if !strings.Contains(got.Tail, "len=20") {
		t.Fatalf("the command read something else: %q", got.Tail)
	}
	// Now it reads a line it shows: a secret is refused, text is typed.
	if err := r.RunSecret(ctx, key, run.ID, secret); !errors.Is(err, ErrNotHidden) {
		t.Fatalf("typed into a line that is shown: %v", err)
	}
	if err := r.RunInput(ctx, key, run.ID, "hello", true); err != nil {
		t.Fatal(err)
	}
	got = until(t, rec, "the end", func(g Run) bool { return g.State == RunDone })
	if !strings.Contains(got.Tail, "second=hello") || got.Exit == nil || *got.Exit != 0 || got.Wants != "" {
		t.Fatalf("final run %+v", got)
	}
	// Over: nothing more goes into its window.
	for name, err := range map[string]error{
		"text":   r.RunInput(ctx, key, run.ID, "late", true),
		"keys":   r.RunKeys(ctx, key, run.ID, []string{"Enter"}),
		"secret": r.RunSecret(ctx, key, run.ID, secret),
	} {
		if err == nil || errors.Is(err, ErrNotHidden) {
			t.Errorf("%s typed into a command that has ended: %v", name, err)
		}
	}
	if err := r.RunInput(ctx, key, "nope", "x", true); err == nil {
		t.Error("an unknown run was typed into")
	}

	saved, _ := os.ReadFile(filepath.Join(r.runDir, run.ID+".log"))
	argv, _ := os.ReadFile(calls)
	for where, text := range map[string]string{"the daemon's log": log.String(), "the saved output": string(saved), "the card": got.Tail, "a process's arguments": string(argv)} {
		if strings.Contains(text, secret) || strings.Contains(text, "Tr0ub4dor") {
			t.Errorf("the secret is in %s", where)
		}
	}
	// The same record does hold what was typed in the open, so it would
	// have held the secret too.
	if !strings.Contains(string(argv), "hello") || !strings.Contains(string(argv), "load-buffer") {
		t.Fatalf("the calls were not recorded: %q", argv)
	}
	if l := log.String(); !strings.Contains(l, `msg="run secret"`) || !strings.Contains(l, "run secret refused") || strings.Contains(l, "bytes=20") {
		t.Errorf("log: %s", l)
	}
}

func TestRunKeys(t *testing.T) {
	r, rec, _, _, key := runInputRegistry(t, "porthole-test-run-keys")
	ctx := context.Background()
	run, err := r.RunCommand(ctx, key, "sleep 30", false, "dev1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.RunKeys(ctx, key, run.ID, []string{"rm -rf"}); err == nil {
		t.Error("a key that is no key was pressed")
	}
	if err := r.RunKeys(ctx, key, run.ID, nil); err == nil {
		t.Error("no keys, and no error")
	}
	time.Sleep(300 * time.Millisecond)
	if err := r.RunKeys(ctx, key, run.ID, []string{"C-c"}); err != nil {
		t.Fatal(err)
	}
	got := until(t, rec, "the end", func(g Run) bool { return g.State != RunRunning })
	if got.Exit == nil || *got.Exit == 0 {
		t.Fatalf("Ctrl-C did not stop the command: %+v", got)
	}
}
