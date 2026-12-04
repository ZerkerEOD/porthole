package crabitty_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty"
	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty/crabittytest"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// These tests drive a session service of their own, so they never touch
// the user's sessions. They are skipped when Crabitty is not installed or
// is older than this backend needs.
func testClient(t *testing.T) *crabitty.Client {
	t.Helper()
	return crabittytest.New(t)
}

func find(t *testing.T, c *crabitty.Client, id string) (term.Pane, bool) {
	t.Helper()
	panes, err := c.ListPanes(context.Background())
	if err != nil && !errors.Is(err, term.ErrNoServer) {
		t.Fatal(err)
	}
	for _, p := range panes {
		if p.PaneID == id {
			return p, true
		}
	}
	return term.Pane{}, false
}

var sgrRe = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// plain joins a screen's lines without their colours.
func plain(s *term.Screen) string {
	return sgrRe.ReplaceAllString(strings.Join(s.Lines, "\n"), "") + "\n"
}

func waitScreen(t *testing.T, c *crabitty.Client, pane, want string) *term.Screen {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		scr, err := c.Capture(context.Background(), pane, 50)
		if err == nil && strings.Contains(plain(scr), want) {
			return scr
		}
		if time.Now().After(deadline) {
			t.Fatalf("screen never showed %q: %v %v", want, scr, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

const echoLoop = `printf '\033[31mred-start\033[0m\n'; while IFS= read -r l; do echo "got:$l"; done`

func TestNothingRunning(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	if _, err := c.ListPanes(ctx); !errors.Is(err, term.ErrNoServer) {
		t.Fatalf("list with no service: %v", err)
	}
	if _, err := c.Capture(ctx, "c%1", 0); !errors.Is(err, term.ErrNoServer) {
		t.Fatalf("capture with no service: %v", err)
	}
	if err := c.Close(ctx, "c%1", term.ScopePane); !errors.Is(err, term.ErrNotFound) {
		t.Fatalf("close with no service: %v", err)
	}
	// Reading never starts the service.
	if _, err := c.ListPanes(ctx); !errors.Is(err, term.ErrNoServer) {
		t.Fatalf("a read started the service: %v", err)
	}
}

func TestSpawnSendCapture(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	pane, err := c.NewSession(ctx, "t1", "", t.TempDir(), []string{"sh", "-c", echoLoop})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Owns(pane) || !term.ValidPaneID(pane) {
		t.Fatalf("pane %q", pane)
	}
	p, ok := find(t, c, pane)
	if !ok || p.SessionName != "t1" || p.Backend != crabitty.Name || p.PID <= 0 || p.Dead || p.Attached != 0 ||
		!strings.HasPrefix(p.SessionID, "$") || !strings.HasPrefix(p.TabID, "@") || !p.SizePinned || p.Width != 220 || p.Height != 60 {
		t.Fatalf("pane facts: %+v (listed %v)", p, ok)
	}
	// The pid is the program's own, so a process can be mapped to its pane.
	if b, err := os.ReadFile("/proc/" + itoa(p.PID) + "/environ"); err == nil && !strings.Contains(string(b), "CRABITTY_PANE="+strings.TrimPrefix(pane, "c%")) {
		t.Fatalf("pid %d is not the pane's program", p.PID)
	}
	// Colours reach the screen as SGR sequences and nothing else.
	scr := waitScreen(t, c, pane, "red-start")
	if !strings.Contains(scr.Lines[0], "\x1b[") || scr.Width != 220 || scr.Height != 60 {
		t.Fatalf("first line %q, size %dx%d", scr.Lines[0], scr.Width, scr.Height)
	}
	if len(scr.Lines) > 5 {
		t.Fatalf("blank rows below the text were kept: %d lines", len(scr.Lines))
	}
	// Literal text with shell metacharacters must arrive unchanged.
	in := `hello $(id) "quoted" ; echo nope`
	if err := c.SendText(ctx, pane, in, true); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, pane, "got:"+in)
	// Text that looks like an option, and a lone dash.
	if err := c.SendText(ctx, pane, "--paste -t x", true); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, pane, "got:--paste -t x")
	if err := c.SendText(ctx, pane, "-", true); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, pane, "got:-\n")
	// Several lines go as one paste.
	if err := c.SendText(ctx, pane, "line a\nline b", true); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, pane, "got:line b")
	// Keys: named keys and characters in order, a dash and a space among them.
	if err := c.SendKeys(ctx, pane, []string{"z", "C-u", "x", "-", " ", "y", "Enter"}); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, pane, "got:x- y")
	for _, k := range []string{"PageUp", "PageDown", "Home", "End", "DC", "IC", "S-Enter", "M-Enter", "C-Enter", "F8", "BTab", "Space", "BSpace", "Escape", "Tab", "Up", "Down", "Left", "Right"} {
		if err := c.SendKeys(ctx, pane, []string{k}); err != nil {
			t.Fatalf("key %s: %v", k, err)
		}
	}
	if err := c.SendKeys(ctx, pane, []string{"rm -rf /"}); err == nil {
		t.Fatal("multi-char key accepted")
	}
	if err := c.SendKeys(ctx, pane, []string{";"}); err == nil {
		t.Fatal("semicolon accepted")
	}
	for _, bad := range []string{"%1", "c%", "t1", "c%1; kill-server", "c%999999999"} {
		if err := c.SendText(ctx, bad, "x", false); err == nil {
			t.Fatalf("pane id %q accepted", bad)
		}
	}
	if c.Attached(ctx, "t1") {
		t.Fatal("a session nobody looks at counts as attached")
	}
	if !c.Attached(ctx, "no-such-session") {
		t.Fatal("an unknown session must count as attached")
	}
	if _, err := c.NewSession(ctx, "t1", "", t.TempDir(), []string{"true"}); err == nil {
		t.Fatal("a second session of the same name was started")
	}
	if _, err := c.NewSession(ctx, "bad name", "", t.TempDir(), []string{"true"}); err == nil {
		t.Fatal("bad session name accepted")
	}
	if err := c.CloseSession(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := find(t, c, pane); ok {
		t.Fatal("session still there")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// Close takes exactly what its scope names: one pane, a tab with every pane
// in it, or the session, and never a session whose name starts the same.
func TestTabsAndCloseScopes(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	dir := t.TempDir()
	sleep := []string{"sh", "-c", "sleep 60"}
	first, err := c.NewSession(ctx, "s1", "", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	near, err := c.NewSession(ctx, "s10", "", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	// A program that ignores the hang-up is ended all the same.
	tab, err := c.NewTab(ctx, "s1", "ph-run-abc", dir, []string{"sh", "-c", `trap "" HUP; echo "$1"; sleep 60`, "x", "arg with $(id) ; spaces"})
	if err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, tab, "arg with $(id) ; spaces")
	if n, err := c.TabName(ctx, tab); err != nil || n != "ph-run-abc" {
		t.Fatalf("tab name %q %v", n, err)
	}
	// A session's first tab has no name: the session's stands for it.
	if n, err := c.TabName(ctx, first); err != nil || n != "s1" {
		t.Fatalf("first tab's name %q %v", n, err)
	}
	// The exact name: "s1" is also how "s10" starts.
	tabNear, err := c.NewTab(ctx, "s10", "other", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	// A second pane in the tab, made as a person would split it.
	split0 := exec.Command("crabitty", "split", "-t", strings.TrimPrefix(tab, "c"), "-d", "--json", "-c", dir, "--", "sh", "-c", "sleep 60")
	split0.Env = append(os.Environ(), c.Env...)
	out, err := split0.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"pane":`) {
		t.Fatalf("split answered %s", out)
	}
	pt, _ := find(t, c, tab)
	var split string
	panes, _ := c.ListPanes(ctx)
	for _, p := range panes {
		if p.TabID == pt.TabID && p.PaneID != tab {
			split = p.PaneID
		}
	}
	if split == "" || len(panes) != 5 {
		t.Fatalf("panes before: %+v", panes)
	}
	has := func(id string) bool { _, ok := find(t, c, id); return ok }

	if err := c.Close(ctx, split, term.ScopePane); err != nil {
		t.Fatal(err)
	}
	if has(split) || !has(tab) {
		t.Fatal("pane close took the wrong pane")
	}
	pid := pt.PID
	if err := c.Close(ctx, tab, term.ScopeTab); err != nil {
		t.Fatal(err)
	}
	if has(tab) || !has(first) || !has(tabNear) {
		t.Fatal("tab close took the wrong panes")
	}
	if _, err := os.Stat("/proc/" + itoa(pid)); err == nil {
		if b, _ := os.ReadFile("/proc/" + itoa(pid) + "/stat"); !strings.Contains(string(b), ") Z ") {
			t.Fatalf("the program that ignored the hang-up still runs (pid %d)", pid)
		}
	}
	if err := c.Close(ctx, tab, term.ScopeTab); !errors.Is(err, term.ErrNotFound) {
		t.Fatalf("closing a tab that is gone: %v", err)
	}
	if err := c.Close(ctx, first, term.ScopeSession); err != nil {
		t.Fatal(err)
	}
	if has(first) || !has(near) || !has(tabNear) {
		t.Fatal("session close took the wrong session")
	}
	if err := c.Close(ctx, first, term.ScopePane); !errors.Is(err, term.ErrNotFound) {
		t.Fatalf("closing a pane that is gone: %v", err)
	}
	if err := c.Close(ctx, near, "window"); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if _, err := c.NewTab(ctx, "s1;x", "n", dir, []string{"true"}); err == nil {
		t.Fatal("bad session name accepted")
	}
	if _, err := c.NewTab(ctx, "s1", "n", dir, []string{"true"}); err == nil {
		t.Fatal("a tab was opened in a session that is gone, or in one whose name starts the same")
	}
}

// A pane whose program ended is kept, listed as dead without a pid, and can
// be closed.
func TestDeadPaneIsListedAndClosable(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	pane, err := c.NewSession(ctx, "d1", "", t.TempDir(), []string{"sh", "-c", "echo last-words; exit 3"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		p, ok := find(t, c, pane)
		if ok && p.Dead && p.PID == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pane not listed as dead: %+v (listed %v)", p, ok)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Its last screen can still be read.
	waitScreen(t, c, pane, "last-words")
	if err := c.SendText(ctx, pane, "x", false); err == nil {
		t.Fatal("typing into an ended program succeeded")
	}
	if err := c.Close(ctx, pane, term.ScopePane); err != nil {
		t.Fatal(err)
	}
	if _, ok := find(t, c, pane); ok {
		t.Fatal("dead pane still listed")
	}
}

func TestResizeAndUnpin(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	pane, err := c.NewSession(ctx, "r1", "", t.TempDir(), []string{"sh", "-c", "sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resize(ctx, pane, 100, 30); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		p, _ := find(t, c, pane)
		if p.Width == 100 && p.Height == 30 && p.SizePinned {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("size not taken: %+v", p)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := c.Resize(ctx, pane, 5, 5); err == nil {
		t.Fatal("size out of range accepted")
	}
	p, _ := find(t, c, pane)
	if err := c.Unpin(ctx, p.SessionID); err != nil {
		t.Fatal(err)
	}
	if p, _ := find(t, c, pane); p.SizePinned {
		t.Fatalf("still pinned: %+v", p)
	}
	if err := c.Unpin(ctx, "r1"); err == nil {
		t.Fatal("a name was taken for a session id")
	}
}

// Follow reports a pane's screen when it changes, with the rows above the
// screen, for several panes over one stream, and ends when they are gone.
func TestFollow(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	dir := t.TempDir()
	a, err := c.NewSession(ctx, "f1", "", dir, []string{"sh", "-c", `i=0; while [ $i -lt 100 ]; do echo "old-$i"; i=$((i+1)); done; ` + echoLoop})
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.NewTab(ctx, "f1", "two", dir, []string{"sh", "-c", echoLoop})
	if err != nil {
		t.Fatal(err)
	}
	waitScreen(t, c, a, "red-start")
	waitScreen(t, c, b, "red-start")

	var mu sync.Mutex
	seen := map[string][]string{} // pane -> the screens it was sent, joined
	fctx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- c.Follow(fctx, []string{a, b}, 200, func(id string, s *term.Screen) {
			mu.Lock()
			seen[id] = append(seen[id], plain(s))
			mu.Unlock()
		})
	}()
	saw := func(id, want string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, s := range seen[id] {
				if strings.Contains(s, want) {
					return true
				}
			}
			return false
		}
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				mu.Lock()
				defer mu.Unlock()
				t.Fatalf("timed out waiting for %s; frames: a=%d b=%d", what, len(seen[a]), len(seen[b]))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// The first frame of each pane, the first with what scrolled off above it.
	wait("the first frames", func() bool { return saw(a, "red-start")() && saw(b, "red-start")() })
	wait("the rows above the screen", saw(a, "old-0\n"))
	if err := c.SendText(ctx, b, "to-b", true); err != nil {
		t.Fatal(err)
	}
	wait("a change in the second pane", saw(b, "got:to-b"))
	if saw(a, "got:to-b")() {
		t.Fatal("a frame went to the wrong pane")
	}
	// Rows that scroll off after the first frame are read again.
	if err := c.SendText(ctx, a, "marker-1", true); err != nil {
		t.Fatal(err)
	}
	wait("a change in the first pane", saw(a, "got:marker-1"))
	mu.Lock()
	lastA := seen[a][len(seen[a])-1]
	mu.Unlock()
	if !strings.Contains(lastA, "old-9") {
		t.Fatal("the rows above the screen were dropped after the first frame")
	}
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Follow did not stop")
	}

	// It ends by itself when every pane is gone, and refuses a pane that
	// does not exist.
	done = make(chan error, 1)
	go func() { done <- c.Follow(ctx, []string{b}, 0, func(string, *term.Screen) {}) }()
	time.Sleep(300 * time.Millisecond)
	if err := c.Close(ctx, b, term.ScopePane); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("Follow did not end when its pane closed")
	}
	if err := c.Follow(ctx, []string{"c%999999"}, 0, func(string, *term.Screen) {}); err == nil {
		t.Fatal("following a pane that does not exist succeeded")
	}
	if err := c.Follow(ctx, []string{"%1"}, 0, func(string, *term.Screen) {}); err == nil {
		t.Fatal("a tmux pane id was followed")
	}
}
