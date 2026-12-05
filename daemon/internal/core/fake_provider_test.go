package core

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// These tests drive the registry with providers that have no CLI behind
// them: what the registry does must follow from the Provider interface and
// its capabilities alone.

func fakeRegistry(t *testing.T, provs ...provider.Provider) (*Registry, string) {
	t.Helper()
	bin, log := fakeTmux(t)
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	return NewWith(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), provs), log
}

func fakeTranscript(t *testing.T, f *providertest.Fake, id, cwd string) string {
	t.Helper()
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path, err := f.WriteTranscript(id,
		transcript.Event{Type: transcript.TypeMeta, TS: ts, Meta: map[string]any{"cwd": cwd, "title": "a fake session"}},
		transcript.Event{Type: transcript.TypeUser, TS: ts, Text: "hello"},
		transcript.Event{Type: transcript.TypeStatus, TS: ts, Status: transcript.StatusBusy},
		transcript.Event{Type: transcript.TypeText, TS: ts, Text: "hi", Model: "fake-1"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFakeProviderLiveScan(t *testing.T) {
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true}}
	path := fakeTranscript(t, f, "s1", "/work/repo")
	var gotEnv provider.LiveEnv
	f.Running = func(env provider.LiveEnv) []provider.Live {
		gotEnv = env
		var out []provider.Live
		for _, pr := range env.Procs {
			out = append(out, provider.Live{SessionID: "s1", Cwd: pr.PaneCwd, ProfileDir: f.Home, Path: path, PID: pr.PID, Kind: "interactive", Status: transcript.StatusUnknown})
		}
		return out
	}
	r, _ := fakeRegistry(t, f)
	procs := map[int]proc.Process{
		10: {PID: 10, PPID: 1, Name: "fish"},
		11: {PID: 11, PPID: 10, Name: "fake", Args: "fake"},
		12: {PID: 12, PPID: 1, Name: "claude", Args: "claude"}, // no provider here handles it
	}
	panes := []term.Pane{{PaneID: "%4", PID: 10, SessionName: "work", WindowName: "main", Path: "/work/repo"}}
	r.scanWith(context.Background(), procs, panes)

	if want := []provider.Proc{{PID: 11, PaneCwd: "/work/repo"}}; !reflect.DeepEqual(gotEnv.Procs, want) {
		t.Fatalf("Live got procs %+v, want %+v", gotEnv.Procs, want)
	}
	if len(gotEnv.Profiles) != 1 || gotEnv.Profiles[0].Dir != f.Home {
		t.Fatalf("Live got profiles %+v", gotEnv.Profiles)
	}
	ss := r.Sessions()
	if len(ss) != 1 {
		t.Fatalf("sessions = %+v", ss)
	}
	s := ss[0]
	if s.Key != "fake:s1" || s.Provider != "fake" || !s.Running || !s.Controllable || s.PaneID != "%4" || s.TmuxSession != "work" || s.PID != 11 {
		t.Fatalf("session = %+v", s)
	}
	if s.Title != "a fake session" || s.Cwd != "/work/repo" || s.Repo != "repo" || s.LastPrompt != "hello" || s.Model != "fake-1" || s.TranscriptPath != path {
		t.Fatalf("summary not applied: %+v", s)
	}
	// Claude-only fields stay empty for a provider without those features.
	if s.PermissionMode != "" || s.Queued != nil || s.Agents != nil || s.Usage != nil {
		t.Fatalf("session carries features its provider lacks: %+v", s)
	}

	// Its status comes from the transcript, with nobody reading the session.
	if s.Status != transcript.StatusBusy {
		t.Fatalf("status = %s, want busy from the transcript", s.Status)
	}

	// It still does once someone reads it.
	evs, _, err := r.Subscribe("fake:s1", 0, 100)
	if err != nil || len(evs) != 4 {
		t.Fatalf("subscribe: %d events, err %v", len(evs), err)
	}
	r.scanWith(context.Background(), procs, panes)
	if s, _ := r.Get("fake:s1"); s.Status != transcript.StatusBusy {
		t.Fatalf("status = %s, want busy from the transcript", s.Status)
	}

	// The process is gone.
	r.scanWith(context.Background(), map[int]proc.Process{}, nil)
	if s, _ := r.Get("fake:s1"); s.Running || s.Status != transcript.StatusExited || s.PaneID != "" {
		t.Fatalf("after exit: %+v", s)
	}
}

func TestFakeProviderHistoryAndSkills(t *testing.T) {
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true}}
	// History lists transcripts of at least 2 KiB; pad with one long reply.
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	long := make([]byte, 3000)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := f.WriteTranscript("old",
		transcript.Event{Type: transcript.TypeMeta, TS: ts, Meta: map[string]any{"cwd": "/work/repo", "title": "an old one"}},
		transcript.Event{Type: transcript.TypeText, TS: ts, Text: string(long)},
	); err != nil {
		t.Fatal(err)
	}
	fakeTranscript(t, f, "tiny", "/work/repo") // under 2 KiB: not listed
	if err := os.MkdirAll(filepath.Join(f.Home, "skills", "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.Home, "skills", "deploy", "SKILL.md"), []byte("---\nname: deploy\ndescription: Ship it\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := fakeRegistry(t, f)
	r.discoverProfiles(nil)
	r.indexHistory()
	ss := r.Sessions()
	if len(ss) != 1 || ss[0].Key != "fake:old" || ss[0].Status != transcript.StatusExited || ss[0].Running || ss[0].Profile != f.Home || ss[0].Title != "an old one" {
		t.Fatalf("history = %+v", ss)
	}
	var names []string
	for _, sk := range r.Skills("fake", "") {
		names = append(names, sk.Provider+"/"+sk.Source+"/"+sk.Name)
	}
	if want := []string{"fake/user/deploy", "fake/builtin/help"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("skills = %v, want %v", names, want)
	}
	if got := r.Skills("other", ""); len(got) != 0 {
		t.Fatalf("skills of an unknown provider = %v", got)
	}
}

func TestFakeProviderSpawn(t *testing.T) {
	plain := &providertest.Fake{ID: "plain", Home: t.TempDir()}
	moded := &providertest.Fake{ID: "moded", Home: t.TempDir(), CapsV: provider.Caps{Modes: []string{"default", "plan"}}}
	r, log := fakeRegistry(t, plain, moded)
	ws := t.TempDir()
	r.workspaces = []string{ws}

	ph, err := r.Spawn(context.Background(), SpawnRequest{Provider: "plain", Dir: ws, Resume: "abc", PermissionMode: "plan", Model: "m1", Prompt: "--not a flag"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := spawnedArgv(t, log), []string{"plain", "--resume", "abc", "--mode", "plan", "--model", "m1", "--", "--not a flag"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	if ph.Key != "plain:pending:%1" || ph.PermissionMode != "" {
		t.Fatalf("placeholder = %+v", ph)
	}

	ph, err = r.Spawn(context.Background(), SpawnRequest{Provider: "moded", Dir: ws})
	if err != nil {
		t.Fatal(err)
	}
	if ph.PermissionMode != ModeDefault {
		t.Fatalf("a provider with modes starts in %q", ph.PermissionMode)
	}

	if _, err := r.Spawn(context.Background(), SpawnRequest{Provider: "claude", Dir: ws}); err == nil {
		t.Fatal("spawned a provider this registry does not have")
	}
	if _, err := r.Spawn(context.Background(), SpawnRequest{Provider: "plain", Dir: ws, Model: "-x"}); err == nil {
		t.Fatal("a provider's refusal was ignored")
	}
}

// Two providers that both match a process: the first one has it.
func TestFakeProviderMatchOrder(t *testing.T) {
	a := &providertest.Fake{ID: "first", ProcName: "agent", Home: t.TempDir()}
	b := &providertest.Fake{ID: "second", ProcName: "agent", Home: t.TempDir()}
	procs := map[int]proc.Process{7: {PID: 7, PPID: 1, Name: "agent"}}
	got := mapCLIProcs(nil, procs, []provider.Provider{a, b})
	if got[7].provider != "first" {
		t.Fatalf("matched %q", got[7].provider)
	}
	if got := mapCLIProcs(nil, procs, []provider.Provider{b, a}); got[7].provider != "second" {
		t.Fatalf("matched %q", got[7].provider)
	}
}

// What a session can do follows its provider's capabilities.
func TestFakeProviderCapabilities(t *testing.T) {
	bare := &providertest.Fake{ID: "bare", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true}}
	full := &providertest.Fake{ID: "full", Home: t.TempDir(), CapsV: provider.Caps{Hooks: true, PromptHook: true, Queue: true, Bang: true, Modes: []string{"default"}, ModeSwitch: true}}
	r, _ := fakeRegistry(t, bare, full)
	for _, name := range []string{"bare", "full", "nobody"} {
		r.upsert(Session{Key: name + ":s", ID: "s", Provider: name, Running: true, Controllable: true, PaneID: "%1", Status: transcript.StatusIdle})
	}

	// Queue.
	for name, want := range map[string]int{"bare": 0, "full": 1, "nobody": 0} {
		r.SetQueued(name+":s", []string{"next"})
		if s, _ := r.Get(name + ":s"); len(s.Queued) != want {
			t.Errorf("%s: %d queued, want %d", name, len(s.Queued), want)
		}
	}
	// Mode switching.
	for _, name := range []string{"bare", "nobody"} {
		if _, err := r.SetMode(context.Background(), name+":s", ModePlan); err == nil {
			t.Errorf("%s: mode switch accepted", name)
		}
	}
	// Subagents.
	for _, name := range []string{"bare", "full", "nobody"} {
		if _, err := r.agentPath(name+":s", "abc"); err == nil {
			t.Errorf("%s: has subagents", name)
		}
	}
	// A new wait for notices starts when a session without a prompt hook
	// turns busy; one with a prompt hook resets on the hook. A session of
	// no known provider is left alone.
	for name, wantReset := range map[string]bool{"bare": true, "full": false, "nobody": false} {
		key := name + ":s"
		r.gate.Input(key, "waiting")
		s, _ := r.Get(key)
		s.Status = transcript.StatusBusy
		r.upsert(s)
		r.gate.mu.Lock()
		reset := !r.gate.waits[key].input
		r.gate.mu.Unlock()
		if reset != wantReset {
			t.Errorf("%s: gate reset = %v, want %v", name, reset, wantReset)
		}
	}
	// A session whose provider is not registered cannot be read.
	r.mu.Lock()
	r.sessions["nobody:s"].TranscriptPath = "/nowhere.jsonl"
	r.mu.Unlock()
	if _, _, err := r.Subscribe("nobody:s", 0, 10); err == nil {
		t.Error("subscribed to a session of an unknown provider")
	}
	if _, _, err := r.History("nobody:s", 0, 10); err == nil {
		t.Error("read the history of a session of an unknown provider")
	}
}

// A disabled provider is not scanned and cannot be spawned, but the
// sessions already in its history stay readable.
func TestFakeProviderDisabled(t *testing.T) {
	f := &providertest.Fake{ID: "codex", Home: t.TempDir()} // takes the [codex] config section
	called := false
	f.Running = func(provider.LiveEnv) []provider.Live { called = true; return nil }
	r, _ := fakeRegistry(t, f)
	off := false
	r.cfg.Codex.Enabled = &off
	r.scanWith(context.Background(), map[int]proc.Process{5: {PID: 5, Name: "codex"}}, nil)
	if called {
		t.Fatal("a disabled provider was asked for its sessions")
	}
	ws := t.TempDir()
	r.workspaces = []string{ws}
	if _, err := r.Spawn(context.Background(), SpawnRequest{Provider: "codex", Dir: ws}); err == nil {
		t.Fatal("spawned a disabled provider")
	}
}

// A scan that cannot tell what a session is doing must not erase what its
// hooks last reported, but only where hooks report both the prompt and the
// end of the turn. Where the transcript records the status, the scan reads
// it there, and a status no hook would correct is not kept.
func TestScanKeepsHookStatus(t *testing.T) {
	for _, c := range []struct {
		name       string
		promptHook bool
		want       string
		restarted  string
	}{
		{"prompt hook", true, transcript.StatusIdle, transcript.StatusUnknown},
		// The fixture's transcript ends in the middle of a turn.
		{"no prompt hook", false, transcript.StatusBusy, transcript.StatusBusy},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{Hooks: c.promptHook, PromptHook: c.promptHook, TranscriptStatus: !c.promptHook}}
			path := fakeTranscript(t, f, "s1", "/work/repo")
			f.Running = func(env provider.LiveEnv) []provider.Live {
				var out []provider.Live
				for _, pr := range env.Procs {
					out = append(out, provider.Live{SessionID: "s1", Cwd: "/work/repo", ProfileDir: f.Home, Path: path, PID: pr.PID, Kind: "interactive", Status: transcript.StatusUnknown})
				}
				return out
			}
			r, _ := fakeRegistry(t, f)
			procs := map[int]proc.Process{11: {PID: 11, PPID: 1, Name: "fake", Args: "fake"}}
			r.scanWith(context.Background(), procs, nil)
			r.SetStatus("fake:s1", transcript.StatusIdle) // what a hook does at a turn end
			r.scanWith(context.Background(), procs, nil)
			if s, _ := r.Get("fake:s1"); s.Status != c.want {
				t.Fatalf("status after the next scan = %s, want %s", s.Status, c.want)
			}
			// A session that has exited starts over when it runs again.
			r.scanWith(context.Background(), map[int]proc.Process{}, nil)
			r.scanWith(context.Background(), procs, nil)
			if s, _ := r.Get("fake:s1"); s.Status != c.restarted {
				t.Fatalf("status of a restarted session = %s, want %s", s.Status, c.restarted)
			}
		})
	}
}
