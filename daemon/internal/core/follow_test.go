package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// followTerm is a terminal that follows panes: every Follow is recorded and
// runs until it is stopped or told to fail.
type followTerm struct {
	mu       sync.Mutex
	follows  [][]string // the panes of each Follow, in start order
	running  int
	fail     error // returned by the next Follow at once
	captures int
	unpinned []string
	emit     map[string]func(*term.Screen) // pane -> the running follow's callback
}

func (f *followTerm) Name() string                   { return "ft" }
func (f *followTerm) Owns(id string) bool            { return strings.HasPrefix(id, "c%") }
func (f *followTerm) Available(context.Context) bool { return true }
func (f *followTerm) ListPanes(context.Context) ([]term.Pane, error) {
	return nil, term.ErrNoServer
}
func (f *followTerm) Capture(context.Context, string, int) (*term.Screen, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captures++
	return &term.Screen{Lines: []string{"polled"}}, nil
}
func (f *followTerm) SendText(context.Context, string, string, bool) error { return nil }
func (f *followTerm) SendKeys(context.Context, string, []string) error     { return nil }
func (f *followTerm) NewSession(context.Context, string, string, string, []string) (string, error) {
	return "c%1", nil
}
func (f *followTerm) NewTab(context.Context, string, string, string, []string) (string, error) {
	return "c%2", nil
}
func (f *followTerm) TabName(context.Context, string) (string, error) { return "", nil }
func (f *followTerm) Close(context.Context, string, term.Scope) error { return nil }
func (f *followTerm) CloseSession(context.Context, string) error      { return nil }
func (f *followTerm) Attached(context.Context, string) bool           { return false }
func (f *followTerm) Resize(context.Context, string, int, int) error  { return nil }
func (f *followTerm) Unpin(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unpinned = append(f.unpinned, id)
	return nil
}

func (f *followTerm) Follow(ctx context.Context, panes []string, _ int, each func(string, *term.Screen)) error {
	f.mu.Lock()
	if err := f.fail; err != nil {
		f.fail = nil
		f.follows = append(f.follows, panes)
		f.mu.Unlock()
		return err
	}
	f.follows = append(f.follows, append([]string(nil), panes...))
	f.running++
	if f.emit == nil {
		f.emit = map[string]func(*term.Screen){}
	}
	for _, p := range panes {
		p := p
		f.emit[p] = func(s *term.Screen) { each(p, s) }
	}
	f.mu.Unlock()
	<-ctx.Done()
	f.mu.Lock()
	f.running--
	f.mu.Unlock()
	return ctx.Err()
}

func (f *followTerm) state() (starts, running, captures int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.follows), f.running, f.captures
}

func followFixture(t *testing.T) (*Registry, *followTerm, *paneRec) {
	t.Helper()
	ft := &followTerm{}
	r := New(config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.tm = term.NewMux(ft)
	r.followRetry = 150 * time.Millisecond
	rec := &paneRec{}
	r.AddListener(rec)
	return r, ft, rec
}

// One follow serves all the subscribed panes of a terminal that can follow;
// it is replaced when the set changes and stopped when nothing is left, and
// its panes are not polled while it runs.
func TestSyncFollowTracksSubscriptions(t *testing.T) {
	r, ft, rec := followFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.upsert(Session{Key: "claude:a", Provider: "claude", Running: true, Controllable: true, PaneID: "c%1"})
	r.upsert(Session{Key: "claude:b", Provider: "claude", Running: true, Controllable: true, PaneID: "c%2"})

	r.pollPanes(ctx)
	if starts, _, _ := ft.state(); starts != 0 {
		t.Fatal("a follow started with nothing subscribed")
	}
	if _, err := r.SubscribePane(ctx, "claude:a"); err != nil {
		t.Fatal(err)
	}
	_, _, base := ft.state() // the subscribe's own first screen
	r.pollPanes(ctx)
	waitFor(t, "the follow to start", func() bool { _, running, _ := ft.state(); return running == 1 })
	for i := 0; i < 3; i++ {
		r.pollPanes(ctx)
	}
	if starts, running, caps := ft.state(); starts != 1 || running != 1 || caps != base {
		t.Fatalf("after polls: %d follows started, %d running, %d captures (was %d)", starts, running, caps, base)
	}
	// What the follow reports goes out under the session's key, once.
	ft.mu.Lock()
	emit := ft.emit["c%1"]
	ft.mu.Unlock()
	emit(&term.Screen{Lines: []string{"followed-1"}})
	emit(&term.Screen{Lines: []string{"followed-1"}})
	rec.mu.Lock()
	n := len(rec.screens["claude:a"])
	rec.mu.Unlock()
	if n != 1 || !rec.saw("claude:a", "followed-1") {
		t.Fatalf("%d screens delivered: %v", n, rec.screens)
	}

	// A second pane: the follow is replaced by one for both.
	if _, err := r.SubscribePane(ctx, "claude:b"); err != nil {
		t.Fatal(err)
	}
	r.pollPanes(ctx)
	waitFor(t, "the follow for both panes", func() bool {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		if ft.running != 1 || len(ft.follows) != 2 {
			return false
		}
		got := append([]string(nil), ft.follows[1]...)
		sort.Strings(got)
		return strings.Join(got, ",") == "c%1,c%2"
	})

	// Nothing subscribed: it stops.
	r.UnsubscribePane("claude:a")
	r.UnsubscribePane("claude:b")
	r.pollPanes(ctx)
	waitFor(t, "the follow to stop", func() bool { _, running, _ := ft.state(); return running == 0 })
	// A screen that arrives late for a key nobody watches is not sent.
	emit(&term.Screen{Lines: []string{"late"}})
	if rec.saw("claude:a", "late") {
		t.Fatal("a screen went out for a pane nobody subscribes to")
	}
}

// While a terminal's follow cannot run its panes are polled, and the follow
// is tried again after a while.
func TestSyncFollowFallsBackToPolling(t *testing.T) {
	r, ft, rec := followFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.upsert(Session{Key: "claude:a", Provider: "claude", Running: true, Controllable: true, PaneID: "c%1"})
	if _, err := r.SubscribePane(ctx, "claude:a"); err != nil {
		t.Fatal(err)
	}
	ft.mu.Lock()
	ft.fail = errors.New("limit")
	ft.mu.Unlock()
	r.pollPanes(ctx) // starts a follow, which fails at once
	waitFor(t, "the failed follow to be noted", func() bool {
		r.follows.mu.Lock()
		defer r.follows.mu.Unlock()
		st := r.follows.by["ft"]
		return st != nil && !st.alive
	})
	_, _, before := ft.state()
	r.pollPanes(ctx)
	if _, _, after := ft.state(); after != before+1 {
		t.Fatalf("pane not polled while its follow is down: %d -> %d captures", before, after)
	}
	if !rec.saw("claude:a", "polled") {
		t.Fatal("the polled screen was not delivered")
	}
	if starts, _, _ := ft.state(); starts != 1 {
		t.Fatalf("follow retried at once: %d starts", starts)
	}
	waitFor(t, "the follow to be tried again", func() bool {
		r.pollPanes(ctx)
		_, running, _ := ft.state()
		return running == 1
	})
}

// A session the daemon started takes the attached window's size once
// someone attaches; sessions of others, and ones nobody looks at, are left.
func TestUnpinAttached(t *testing.T) {
	r, ft, _ := followFixture(t)
	mine := "ph-claude-0123abcd"
	r.unpinAttached(context.Background(), []term.Pane{
		{Backend: "ft", PaneID: "c%1", SessionName: mine, SessionID: "$1", SizePinned: true, Attached: 1},
		{Backend: "ft", PaneID: "c%2", SessionName: mine, SessionID: "$1", SizePinned: true, Attached: 1},
		{Backend: "ft", PaneID: "c%3", SessionName: "ph-claude-89abcdef", SessionID: "$2", SizePinned: true, Attached: 0},
		{Backend: "ft", PaneID: "c%4", SessionName: "default-1", SessionID: "$3", SizePinned: true, Attached: 2},
		{Backend: "ft", PaneID: "c%5", SessionName: "ph-claude-00000000", SessionID: "$4", SizePinned: false, Attached: 1},
	})
	if got := strings.Join(ft.unpinned, ","); got != "$1" {
		t.Fatalf("unpinned %q", got)
	}
}
