package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// A terminal interface that leaves its session for a new one ("/new"): the
// session it had is no longer running in the pane, a placeholder stands for
// the one it is about to make, and whoever had the old one open is moved
// there. The first prompt makes the session, which takes the placeholder's
// place.
func TestWindowOnANewSession(t *testing.T) {
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true, Modes: []string{"build", "plan"}}}
	old := fakeTranscript(t, f, "s1", "/work/repo")
	made := fakeTranscript(t, f, "s2", "/work/repo")
	shows := "s1"
	f.Running = func(env provider.LiveEnv) []provider.Live {
		var out []provider.Live
		for _, pr := range env.Procs {
			switch shows {
			case "":
				out = append(out, provider.Live{Fresh: true, Cwd: pr.PaneCwd, ProfileDir: f.Home, PID: pr.PID, Kind: "interactive", Status: transcript.StatusIdle})
			case "s1":
				out = append(out, provider.Live{SessionID: "s1", Cwd: pr.PaneCwd, ProfileDir: f.Home, Path: old, PID: pr.PID, Kind: "interactive", Status: transcript.StatusIdle})
			default:
				out = append(out, provider.Live{SessionID: "s2", Cwd: pr.PaneCwd, ProfileDir: f.Home, Path: made, PID: pr.PID, Kind: "interactive", Status: transcript.StatusIdle})
			}
		}
		return out
	}
	r, _ := fakeRegistry(t, f)
	rec := &recorder{}
	r.AddListener(rec)
	procs := map[int]proc.Process{
		10: {PID: 10, PPID: 1, Name: "fish"},
		11: {PID: 11, PPID: 10, Name: "fake", Args: "fake"},
	}
	panes := []term.Pane{{PaneID: "%4", PID: 10, SessionName: "work", WindowName: "main", Path: "/work/repo", Backend: "tmux"}}
	scan := func() { r.scanWith(context.Background(), procs, panes) }
	replaced := func() []string {
		var out []string
		for _, c := range rec.calls {
			if strings.HasPrefix(c, "replaced:") {
				out = append(out, c)
			}
		}
		return out
	}
	scan()
	if s, ok := r.Get("fake:s1"); !ok || !s.Running || s.PaneID != "%4" {
		t.Fatalf("the session shown: %+v", s)
	}

	shows = ""
	scan()
	ph, ok := r.Get("fake:pending:%4")
	if !ok || !ph.Pending || !ph.Running || !ph.Controllable || ph.PaneID != "%4" || ph.TmuxSession != "" || ph.Terminal != "tmux" || ph.Cwd != "/work/repo" || ph.Status != transcript.StatusIdle || ph.Title != "New Fake session" || ph.PermissionMode != "build" {
		t.Fatalf("placeholder: %+v (found %v)", ph, ok)
	}
	if s, _ := r.Get("fake:s1"); s.Running || s.Status != transcript.StatusExited || s.PaneID != "" {
		t.Fatalf("the session the window left: %+v", s)
	}
	if got := replaced(); len(got) != 1 || got[0] != "replaced:fake:s1>fake:pending:%4" {
		t.Fatalf("replaced %v", got)
	}
	// The app looks for the real session behind a placeholder by pane and
	// by terminal session. So the session that was left is out of the pane
	// before the placeholder is announced, and the placeholder does not
	// name the terminal session, which another agent's session in another
	// pane of it has too.
	var order []string
	for _, c := range rec.calls {
		if c == "upsert:fake:s1" || c == "upsert:fake:pending:%4" || strings.HasPrefix(c, "replaced:") {
			order = append(order, c)
		}
	}
	if n := len(order); n < 3 || strings.Join(order[n-3:], " ") != "upsert:fake:s1 upsert:fake:pending:%4 replaced:fake:s1>fake:pending:%4" {
		t.Fatalf("announced in the order %v", order)
	}
	wire, err := json.Marshal(ph)
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	if err := json.Unmarshal(wire, &sent); err != nil {
		t.Fatal(err)
	}
	if _, named := sent["tmux_session"]; named || sent["pane_id"] != "%4" || sent["pending"] != true || sent["key"] != "fake:pending:%4" {
		t.Fatalf("the placeholder as the app gets it: %s", wire)
	}
	// So does the list a client is given when it connects.
	list, _ := json.Marshal(r.Sessions())
	var listed []map[string]any
	if err := json.Unmarshal(list, &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range listed {
		if e["key"] != "fake:pending:%4" {
			continue
		}
		found = true
		if _, named := e["tmux_session"]; named {
			t.Fatalf("the list names the terminal session of the placeholder: %s", list)
		}
	}
	if !found {
		t.Fatalf("the placeholder is not listed: %s", list)
	}
	// It stays as it is while the window does, and is announced once.
	scan()
	scan()
	if got := replaced(); len(got) != 1 {
		t.Fatalf("announced again: %v", got)
	}
	if _, ok := r.Get("fake:pending:%4"); !ok {
		t.Fatal("the placeholder went while the window is still on a new session")
	}
	// A prompt for it is typed into the pane: there is no session to hand
	// it to any other way.
	if rm, _, ok := r.remoteOf(ph); ok || rm != nil {
		t.Error("a placeholder is prompted through the agent's service")
	}

	// The first prompt made the session.
	shows = "s2"
	scan()
	if b, _ := json.Marshal(mustGet(t, r, "fake:s2")); !strings.Contains(string(b), `"tmux_session":"work"`) {
		t.Fatalf("a real session goes out without its terminal session: %s", b)
	}
	if _, ok := r.Get("fake:pending:%4"); ok {
		t.Fatal("the placeholder outlived the session it stood for")
	}
	s2, ok := r.Get("fake:s2")
	if !ok || !s2.Running || s2.PaneID != "%4" || s2.Spawned {
		t.Fatalf("the new session: %+v", s2)
	}
	if got := replaced(); len(got) != 2 || got[1] != "replaced:fake:pending:%4>fake:s2" {
		t.Fatalf("replaced %v", got)
	}

	// Back to the first session by its tab, with no new session in between
	// this time: it runs in the pane again, and the other does not.
	shows = "s1"
	scan()
	if s, _ := r.Get("fake:s1"); !s.Running || s.PaneID != "%4" {
		t.Fatalf("the first session, shown again: %+v", s)
	}
	if s, _ := r.Get("fake:s2"); s.Running {
		t.Fatalf("the session the window left: %+v", s)
	}
	// And from a new session back to one that exists.
	shows = ""
	scan()
	shows = "s1"
	scan()
	if _, ok := r.Get("fake:pending:%4"); ok {
		t.Fatal("the placeholder stayed after the window went back")
	}
	if got := replaced(); len(got) != 4 || got[2] != "replaced:fake:s1>fake:pending:%4" || got[3] != "replaced:fake:pending:%4>fake:s1" {
		t.Fatalf("replaced %v", got)
	}
}

// A session that is being started has its own placeholder and its own
// steps: a window still on "New session" then is not one that left a
// session.
func TestWindowOfASessionBeingStarted(t *testing.T) {
	f := &providertest.Fake{ID: "fake", Home: t.TempDir()}
	f.Running = func(env provider.LiveEnv) []provider.Live {
		var out []provider.Live
		for _, pr := range env.Procs {
			out = append(out, provider.Live{Fresh: true, Cwd: pr.PaneCwd, PID: pr.PID})
		}
		return out
	}
	r, _ := fakeRegistry(t, f)
	rec := &recorder{}
	r.AddListener(rec)
	r.mu.Lock()
	r.spawned["%4"] = spawnInfo{Provider: "fake", TmuxSession: "ph-fake-1", Dir: "/work/repo"}
	r.mu.Unlock()
	procs := map[int]proc.Process{10: {PID: 10, PPID: 1, Name: "fish"}, 11: {PID: 11, PPID: 10, Name: "fake", Args: "fake"}}
	panes := []term.Pane{{PaneID: "%4", PID: 10, SessionName: "ph-fake-1", Path: "/work/repo"}}
	r.scanWith(context.Background(), procs, panes)
	if _, ok := r.Get("fake:pending:%4"); ok {
		t.Fatal("a second placeholder for a session that is being started")
	}
	r.mu.RLock()
	si := r.spawned["%4"]
	r.mu.RUnlock()
	if si.window {
		t.Fatalf("the start was taken over: %+v", si)
	}
	// A process in no pane the daemon reads cannot be typed into: no
	// placeholder for it.
	r.scanWith(context.Background(), map[int]proc.Process{21: {PID: 21, PPID: 1, Name: "fake", Args: "fake"}}, nil)
	for _, s := range r.Sessions() {
		if s.Pending {
			t.Fatalf("a placeholder with no pane: %+v", s)
		}
	}
}

func mustGet(t *testing.T, r *Registry, key string) Session {
	t.Helper()
	s, ok := r.Get(key)
	if !ok {
		t.Fatalf("no session %s", key)
	}
	return s
}
