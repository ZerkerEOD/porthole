package tmux

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

func TestKeyCommands(t *testing.T) {
	got, err := keyCommands("%3", []string{"C-u", "x", "y", "Enter", "Down", "-", "Enter"})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"send-keys", "-t", "%3", "C-u"},
		{"send-keys", "-t", "%3", "-l", "--", "x", "y"},
		{"send-keys", "-t", "%3", "Enter", "Down"},
		{"send-keys", "-t", "%3", "-l", "--", "-"},
		{"send-keys", "-t", "%3", "Enter"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv:\n got %q\nwant %q", got, want)
	}
	for _, bad := range [][]string{nil, {"rm -rf /"}, {";"}, {"\x01"}, {"Enter", "ab"}} {
		if _, err := keyCommands("%3", bad); err == nil {
			t.Fatalf("keys %q accepted", bad)
		}
	}
	if _, err := keyCommands("3", []string{"Enter"}); err == nil {
		t.Fatal("bad pane id accepted")
	}
}

// These tests drive a private tmux server (-L) so they never touch the
// user's sessions. They are skipped when tmux is not installed.
func testClient(t *testing.T) (*Client, func()) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	sock := "porthole-test-" + strings.ReplaceAll(t.Name(), "/", "-")
	c := &Client{Binary: "tmux"}
	// Route every call through the private socket by wrapping the binary.
	c.Binary = "tmux"
	c.extraArgs = []string{"-L", sock}
	cleanup := func() { _, _ = c.run(context.Background(), "kill-server") }
	return c, cleanup
}

func TestSpawnSendCapture(t *testing.T) {
	c, cleanup := testClient(t)
	defer cleanup()
	ctx := context.Background()
	pane, err := c.NewSession(ctx, "t1", "", t.TempDir(), []string{"sh", "-c", "while read l; do echo \"got:$l\"; done"})
	if err != nil {
		t.Fatal(err)
	}
	if !ValidPaneID(pane) {
		t.Fatalf("pane %q", pane)
	}
	panes, err := c.ListPanes(ctx)
	if err != nil || len(panes) != 1 || panes[0].PaneID != pane || panes[0].SessionName != "t1" {
		t.Fatalf("panes: %+v %v", panes, err)
	}
	if p := panes[0]; p.Backend != Name || !sessionIDRe.MatchString(p.SessionID) || !strings.HasPrefix(p.TabID, "@") || p.Attached != 0 || p.PID <= 0 || p.Dead {
		t.Fatalf("pane facts: %+v", p)
	}
	// Literal text with shell metacharacters must arrive unchanged.
	in := `hello $(id) "quoted" ; echo nope`
	if err := c.SendText(ctx, pane, in, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var scr *term.Screen
	for time.Now().Before(deadline) {
		scr, err = c.Capture(ctx, pane, 50)
		if err == nil && strings.Contains(strings.Join(scr.Lines, "\n"), "got:"+in) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if scr == nil || !strings.Contains(strings.Join(scr.Lines, "\n"), "got:"+in) {
		t.Fatalf("literal text not echoed; screen=%v", scr)
	}
	// Multi-line goes through paste-buffer.
	if err := c.SendText(ctx, pane, "a\nb", true); err != nil {
		t.Fatal(err)
	}
	// Keys: a literal after a named key must be typed, not "-l".
	if err := c.SendKeys(ctx, pane, []string{"C-u", "x", "Enter"}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		scr, err = c.Capture(ctx, pane, 50)
		if err == nil && strings.Contains(strings.Join(scr.Lines, "\n"), "got:x") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if scr == nil || !strings.Contains(strings.Join(scr.Lines, "\n"), "got:x") {
		t.Fatalf("literal key after named key not typed; screen=%v", scr)
	}
	if err := c.SendKeys(ctx, pane, []string{"rm -rf /"}); err == nil {
		t.Fatal("multi-char key accepted")
	}
	if err := c.SendKeys(ctx, pane, []string{";"}); err == nil {
		t.Fatal("semicolon accepted")
	}
	if err := c.SendText(ctx, "%999999999", "x", false); err == nil {
		t.Fatal("bad pane id accepted")
	}
	if err := c.SendText(ctx, "t1; kill-server", "x", false); err == nil {
		t.Fatal("injected target accepted")
	}
	if !c.HasSession(ctx, "t1") || c.HasSession(ctx, "t") {
		t.Fatal("HasSession exact match broken")
	}
	if err := c.CloseSession(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnWrapper(t *testing.T) {
	if w := spawnWrapper(true, true, true, 1); w != nil {
		t.Fatalf("server running: want no wrapper, got %v", w)
	}
	if w := spawnWrapper(false, false, true, 1); w != nil {
		t.Fatalf("no systemd-run: want no wrapper, got %v", w)
	}
	if w := spawnWrapper(false, true, false, 1); w != nil {
		t.Fatalf("outside a service: want no wrapper, got %v", w)
	}
	w := spawnWrapper(false, true, true, 42)
	want := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit", "porthole-tmux-42", "--"}
	if strings.Join(w, " ") != strings.Join(want, " ") {
		t.Fatalf("wrapper = %v", w)
	}
}

func TestNewTabCloseTab(t *testing.T) {
	c, cleanup := testClient(t)
	defer cleanup()
	ctx := context.Background()
	if _, err := c.NewSession(ctx, "w1", "", t.TempDir(), []string{"sh", "-c", "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pane, err := c.NewTab(ctx, "w1", "ph-run-abc", dir, []string{"sh", "-c", "echo \"$1\"; sleep 30", "x", "arg with $(id) ; spaces"})
	if err != nil {
		t.Fatal(err)
	}
	if !ValidPaneID(pane) {
		t.Fatalf("pane %q", pane)
	}
	panes, err := c.ListPanes(ctx)
	if err != nil || len(panes) != 2 {
		t.Fatalf("panes %+v %v", panes, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		scr, err := c.Capture(ctx, pane, 10)
		if err == nil && strings.Contains(strings.Join(scr.Lines, "\n"), "arg with $(id) ; spaces") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("argument not echoed literally: %v %v", scr, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := c.Close(ctx, pane, term.ScopeTab); err != nil {
		t.Fatal(err)
	}
	panes, _ = c.ListPanes(ctx)
	if len(panes) != 1 || panes[0].PaneID == pane {
		t.Fatalf("window not killed: %+v", panes)
	}
	if _, err := c.NewTab(ctx, "w1;x", "n", dir, []string{"true"}); err == nil {
		t.Fatal("bad session name accepted")
	}
	if err := c.Close(ctx, "w1", term.ScopeTab); err == nil {
		t.Fatal("bad pane id accepted")
	}
	if err := c.Close(ctx, pane, term.ScopeTab); err != term.ErrNotFound {
		t.Fatalf("closing a window that is gone: %v", err)
	}
}

// Close takes exactly what its scope names: one pane of a split window, a
// window with every pane in it, or the session, and never a session whose
// name merely starts the same.
func TestCloseScopes(t *testing.T) {
	c, cleanup := testClient(t)
	defer cleanup()
	ctx := context.Background()
	dir := t.TempDir()
	sleep := []string{"sh", "-c", "sleep 30"}
	first, err := c.NewSession(ctx, "s1", "", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.NewSession(ctx, "s10", "", dir, sleep); err != nil {
		t.Fatal(err)
	}
	tab, err := c.NewTab(ctx, "s1", "two", dir, sleep)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.run(ctx, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", tab, "--", "sh", "-c", "sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	split := strings.TrimSpace(out)
	ids := func() map[string]bool {
		t.Helper()
		panes, err := c.ListPanes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, p := range panes {
			m[p.SessionName+" "+p.PaneID] = true
		}
		return m
	}
	if got := ids(); len(got) != 4 {
		t.Fatalf("panes before: %v", got)
	}
	if err := c.Close(ctx, split, term.ScopePane); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 3 || got["s1 "+split] || !got["s1 "+tab] {
		t.Fatalf("after closing one pane: %v", got)
	}
	if err := c.Close(ctx, tab, term.ScopeTab); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 2 || got["s1 "+tab] || !got["s1 "+first] {
		t.Fatalf("after closing the tab: %v", got)
	}
	if err := c.Close(ctx, first, term.ScopeSession); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 1 || !c.HasSession(ctx, "s10") || c.HasSession(ctx, "s1") {
		t.Fatalf("after closing the session: %v", got)
	}
	if err := c.Close(ctx, first, term.ScopePane); err != term.ErrNotFound {
		t.Fatalf("closing a pane that is gone: %v", err)
	}
	if err := c.Close(ctx, first, "window"); err == nil {
		t.Fatal("unknown scope accepted")
	}
}

// A pane kept after its program exited has pane_dead=1 and an empty
// pane_pid; it is listed as dead with no pid, and so is a pane whose pid is
// missing, so neither is ever taken for the parent of a process.
func TestParsePanesMarksDeadPanes(t *testing.T) {
	out := "main\t0\t0\t%1\t4242\t/home/u\tclaude\t/dev/pts/1\t200\t50\t0\t$0\t@0\t1\tmain\n" +
		"main\t1\t0\t%17\t\t/home/u\tsh\t/dev/pts/2\t200\t50\t1\t$0\t@1\t1\tph-run-abcd1234\n" +
		"main\t2\t0\t%18\t0\t/home/u\tsh\t/dev/pts/3\t200\t50\t0\t$0\t@2\t1\tzero\n" +
		"main\t3\t0\t%19\t77\t/home/u\tsh\t/dev/pts/4\t80\t24\t0\t$0\t@3\t1\tname\twith tab\n" +
		"main\t4\t0\tnot-a-pane\t5\t/home/u\tsh\t/dev/pts/5\t80\t24\t0\t$0\t@4\t1\tx\n"
	got := parsePanes(out)
	if len(got) != 4 {
		t.Fatalf("panes %+v", got)
	}
	if p := got[0]; p.PaneID != "%1" || p.PID != 4242 || p.WindowName != "main" || p.Dead || p.SessionID != "$0" || p.TabID != "@0" || p.Attached != 1 || p.Backend != Name {
		t.Fatalf("live pane %+v", p)
	}
	if p := got[1]; p.PaneID != "%17" || !p.Dead || p.PID != 0 || p.WindowName != "ph-run-abcd1234" {
		t.Fatalf("dead pane %+v", p)
	}
	if p := got[2]; p.PaneID != "%18" || !p.Dead || p.PID != 0 {
		t.Fatalf("pane without a pid %+v", p)
	}
	if p := got[3]; p.PaneID != "%19" || p.WindowName != "name\twith tab" {
		t.Fatalf("pane with tab in name %+v", p)
	}
}

// A window whose program ended stays listed, marked dead and without a pid.
func TestListPanesMarksDeadWindow(t *testing.T) {
	c, cleanup := testClient(t)
	defer cleanup()
	ctx := context.Background()
	if _, err := c.NewSession(ctx, "d1", "", t.TempDir(), []string{"sh", "-c", "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	// The program lives long enough for its window's name to be read: one
	// that ends at once can be gone before the question is asked.
	pane, err := c.NewTab(ctx, "d1", "ph-run-dead", t.TempDir(), []string{"sh", "-c", "sleep 0.5"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.TabName(ctx, pane); err != nil || n != "ph-run-dead" {
		t.Fatalf("window name %q %v", n, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		panes, _ := c.ListPanes(ctx)
		dead := false
		for _, p := range panes {
			if p.PaneID == pane && p.Dead && p.PID == 0 && p.WindowName == "ph-run-dead" {
				dead = true
			}
		}
		if len(panes) == 2 && dead {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dead pane not listed as dead: %+v", panes)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
