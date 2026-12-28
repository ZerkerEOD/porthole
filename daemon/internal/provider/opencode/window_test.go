package opencode

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func winLines(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "win_"+name+".ansi"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(b), "\n")
}

// The windows of opencode 2.6.7, captured with their colours.
func TestReadWindow(t *testing.T) {
	long := "Issue 157 URL imports for wor"
	cases := []struct {
		file   string
		fresh  bool
		active int
		tabs   []string
	}{
		{"fresh_no_tabs", true, -1, nil},
		{"one_tab_active", false, 0, []string{"Alpha probe session"}},
		{"three_tabs_same_prefix", false, 2, []string{"Alpha probe session", long, long}},
		{"four_tabs_untitled_active", false, 3, []string{"Alpha probe session", long, long, "New session - 2026-12-28T21:4"}},
		{"fresh_with_tabs", true, -1, []string{"Alpha probe session", long, long, "New session - 2026-12-28T21:4"}},
		{"back_on_first_tab", false, 0, []string{"Alpha probe session", long, long, "New session - 2026-12-28T21:4"}},
		{"fresh_after_clear", true, -1, []string{long, long, "New session - 2026-12-28T21:4"}},
	}
	for _, c := range cases {
		w := readWindow(winLines(t, c.file))
		if !w.known || w.fresh != c.fresh || w.active != c.active || strings.Join(w.tabs, "|") != strings.Join(c.tabs, "|") {
			t.Errorf("%s: %+v", c.file, w)
		}
	}
}

func TestReadWindowOtherScreens(t *testing.T) {
	// A terminal that writes every style out in full, as Crabitty does: a
	// colour's numbers are not styles, and the pointer over a tab draws a
	// cross on its last character.
	row := "\x1b[0;38;2;255;255;255;48;2;20;20;20m   Job cloning from past c\x1b[0;38;2;1;1;1;48;2;20;20;20mon\x1b[0;38;2;204;204;204;48;2;20;20;20m✕\x1b[0;38;2;255;255;255;48;2;8;8;8m    \x1b[0;38;2;128;128;128;48;2;8;8;8mSecond tab\x1b[0;38;2;255;255;255;48;2;32;32;32m \x1b[0;1;38;2;199;199;199;48;2;32;32;32m+\x1b[0;38;2;255;255;255;48;2;32;32;32m \x1b[0;1;38;2;255;255;255;48;2;32;32;32mNew session\x1b[0;38;2;255;255;255;48;2;8;8;8m        \x1b[m"
	if w := readWindow([]string{row, ""}); !w.known || !w.fresh || w.active != -1 || strings.Join(w.tabs, "|") != "Job cloning from past con|Second tab" {
		t.Errorf("full styles: %+v", w)
	}
	shown := "\x1b[0;38;2;128;128;128;48;2;8;8;8m   First tab   \x1b[0;1;38;2;255;255;255;48;2;32;32;32mSecond tab\x1b[0;38;2;128;128;128;48;2;8;8;8m + \x1b[m"
	if w := readWindow([]string{shown}); !w.known || w.fresh || w.active != 1 {
		t.Errorf("second tab shown: %+v", w)
	}
	// A session that is working: a spinner in front of the title, which
	// is the part in bold.
	busy := "\x1b[0;38;2;128;128;128;48;2;8;8;8m   First tab                       \x1b[0;38;2;148;163;184;48;2;33;33;33m⠦\x1b[0;38;2;255;255;255;48;2;33;33;33m \x1b[0;1;38;2;255;255;255;48;2;35;35;35mIssue 157 URL imports for w\x1b[0;38;2;128;128;128;48;2;8;8;8m + \x1b[m"
	if w := readWindow([]string{busy}); !w.known || w.fresh || w.active != 1 || strings.Join(w.tabs, "|") != "First tab|Issue 157 URL imports for w" {
		t.Errorf("a working session's tab: %+v", w)
	}
	if got := tabTitle(" ⠧ Remove the cap✕ "); got != "Remove the cap" {
		t.Errorf("tab title %q", got)
	}
	// The empty window of a tall pane: the logo is in its middle, far from
	// the top.
	tall := make([]string, 60)
	tall[24] = strings.Repeat(" ", 80) + logoMark + " █▀▀▀ █▀▀█ █▀▀█ █▀▀█"
	if w := readWindow(tall); !w.known || !w.fresh || len(w.tabs) != 0 {
		t.Errorf("the empty window of a tall pane: %+v", w)
	}
	unknown := [][]string{
		nil,
		{""},
		{"", "  some other view", "  with no logo"},
		{"  Settings                                   esc"},
		// Tabs with none in bold say nothing of which is shown.
		{"   First tab   Second tab + "},
		// A sentence that ends in a plus is not a row of tabs either.
		{"   2 + 2"},
	}
	for i, lines := range unknown {
		if w := readWindow(lines); w.known {
			t.Errorf("case %d read as a window: %+v", i, w)
		}
	}
	if text, bold := boldRunes("a\x1b[38;2;1;1;1mb\x1b[1mc\x1b[22md\x1b[1;31me\x1b[mf"); string(text) != "abcdef" || bold[1] || !bold[2] || bold[3] || !bold[4] || bold[5] {
		t.Errorf("bold %q %v", string(text), bold)
	}
}

func TestShownSession(t *testing.T) {
	cwd := "/work"
	a := &row{ID: "ses_a", Dir: cwd, Title: "Alpha probe session"}
	b := &row{ID: "ses_b", Dir: cwd, Title: "Issue 157 URL imports for wordlists and rules from the web"}
	c := &row{ID: "ses_c", Dir: cwd, Title: "Issue 157 URL imports for wordlists, second attempt"}
	d := &row{ID: "ses_d", Dir: cwd, Created: 1798494000866}
	e := &row{ID: "ses_e", Dir: "/elsewhere", Title: "Alpha probe session"}
	tu := &tui{pr: provider.Proc{PID: 7}, cwd: cwd, all: map[string]*row{}, order: []*row{a, b, c, d, e}}
	for _, r := range tu.order {
		tu.all[r.ID] = r
	}
	old := readTabs
	t.Cleanup(func() { readTabs = old })
	recs := []tabRecord{{"ses_a", a.Title}, {"ses_b", b.Title}, {"ses_c", c.Title}, {"ses_d", "New session - 2026-12-28T21:40:00.866Z"}}
	readTabs = func(pid int, dir string) []tabRecord {
		if pid != 7 || dir != cwd {
			return nil
		}
		return recs
	}
	// The recorded tabs are the ones drawn: the shown one is named by its
	// place, also where two tabs read alike.
	tu.win = readWindow(winLines(t, "three_tabs_same_prefix"))
	recs = recs[:3]
	if got := tu.shownSession(); got != "ses_c" {
		t.Errorf("third of three: %q", got)
	}
	recs = []tabRecord{{"ses_a", a.Title}, {"ses_b", b.Title}, {"ses_c", c.Title}, {"ses_d", "New session - 2026-12-28T21:40:00.866Z"}}
	tu.win = readWindow(winLines(t, "four_tabs_untitled_active"))
	if got := tu.shownSession(); got != "ses_d" {
		t.Errorf("the untitled session: %q", got)
	}
	tu.win = readWindow(winLines(t, "back_on_first_tab"))
	if got := tu.shownSession(); got != "ses_a" {
		t.Errorf("first tab: %q", got)
	}
	// A record that is not what is drawn (another window wrote it, or it is
	// a moment behind) is not gone by. The name alone still tells a session
	// that no other of the folder starts like; of two that do, neither.
	recs = recs[:2]
	if got := tu.shownSession(); got != "ses_a" {
		t.Errorf("by name: %q", got)
	}
	tu.win = readWindow(winLines(t, "three_tabs_same_prefix"))
	if got := tu.shownSession(); got != "" {
		t.Errorf("two sessions that start alike: %q", got)
	}
	tu.win = readWindow(winLines(t, "four_tabs_untitled_active"))
	if got := tu.shownSession(); got != "ses_d" {
		t.Errorf("the untitled session by when it was made: %q", got)
	}
	// A window on a new session shows none, and one that was not read none
	// that is known.
	tu.win = readWindow(winLines(t, "fresh_with_tabs"))
	if got := tu.shownSession(); got != "" {
		t.Errorf("fresh: %q", got)
	}
	tu.win = window{}
	if got := tu.shownSession(); got != "" {
		t.Errorf("unread: %q", got)
	}
}

// What the window shows decides the session: the tab in bold, and none for
// a window on "New session", whatever was active last.
func TestLiveGoesByTheWindow(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	dir := filepath.Join(home, "sandbox", "share")
	_, w := seed(t, dir)
	cwd := filepath.Join(home, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	run(t, w, `update session_v2 set directory = ?, title = 'Alpha probe session', time_busy = ?, time_idle = ? where id = ?`, cwd, now+1000, now+2000, fxSession)
	tui := osexec.Command("sleep", "30")
	tui.Dir = cwd
	if err := tui.Start(); err != nil {
		t.Skip("cannot start a process:", err)
	}
	defer func() { _ = tui.Process.Kill(); _, _ = tui.Process.Wait() }()
	pid := tui.Process.Pid
	table := map[int]proc.Process{
		pid:         {PID: pid, PPID: 1, Name: "opencode", Args: "/usr/bin/opencode --standalone"},
		os.Getpid(): {PID: os.Getpid(), PPID: pid, Name: "opencode", Args: "opencode serve --stdio --port 0"},
	}
	old := readTabs
	t.Cleanup(func() { readTabs = old; dropPin(pid); forgetShown(pid); noteFresh(pid, false) })
	readTabs = func(int, string) []tabRecord { return []tabRecord{{fxSession, "Alpha probe session"}} }
	p := Provider{}
	screen := "one_tab_active"
	asked := 0
	env := provider.LiveEnv{Profiles: p.Profiles([]string{dir}, nil), Procs: []provider.Proc{{PID: pid}}, Table: table}
	env.Screen = func(got int) []string {
		asked++
		if got != pid || screen == "" {
			return nil
		}
		return winLines(t, screen)
	}
	live := p.Live(context.Background(), env)
	if len(live) != 1 || live[0].SessionID != fxSession || live[0].Fresh || asked != 1 {
		t.Fatalf("the tab shown: %+v (asked %d)", live, asked)
	}
	// "/new": the window is on a session that does not exist yet. The one
	// it showed is not its session any more, however recently it was active.
	screen = "fresh_after_clear"
	live = p.Live(context.Background(), env)
	if len(live) != 1 || !live[0].Fresh || live[0].SessionID != "" || live[0].PID != pid || live[0].Cwd != cwd {
		t.Fatalf("a window on a new session: %+v", live)
	}
	if shownBy(pid) != "" {
		t.Error("the session the window left is still remembered as shown")
	}
	// The window cannot be read for a moment (another view covers its
	// tabs): it is where it was, and does not go back to the session it
	// left because that one was active last.
	screen = ""
	if live = p.Live(context.Background(), env); len(live) != 1 || !live[0].Fresh {
		t.Errorf("an unread window after a new session: %+v", live)
	}
	// A session the daemon has just made for this interface is its session
	// while the window is still on its way there, and until it has shown a
	// session at all.
	pin(pid, fxSession)
	screen = "fresh_no_tabs"
	if live = p.Live(context.Background(), env); len(live) != 1 || live[0].SessionID != fxSession {
		t.Errorf("a started session whose window has not opened it: %+v", live)
	}
	screen = "one_tab_active"
	if live = p.Live(context.Background(), env); len(live) != 1 || live[0].SessionID != fxSession || pinnedTo(pid) != "" {
		t.Errorf("the window has opened it: %+v, pinned %q", live, pinnedTo(pid))
	}
	screen = "fresh_no_tabs"
	if live = p.Live(context.Background(), env); len(live) != 1 || !live[0].Fresh {
		t.Errorf("and has left it again: %+v", live)
	}
}

// The session list of 2.6.7: the search goes by title, so the new session,
// which has none, is reached by its row.
func TestOpenInTUI(t *testing.T) {
	created := int64(1798493802247)
	label := newSessionLabel(created)
	if label != "New session - 2026-12-28T21:36:42.247Z" {
		t.Fatalf("label %q", label)
	}
	list := func(on int) []string {
		rows := []string{"Alpha probe session", label, "Another session"}
		out := []string{"   Alpha probe session           + ", "", "      Search sessions in work                        esc", "      Today"}
		for i, r := range rows {
			if i == on {
				out = append(out, "  ┃   "+r)
			} else {
				out = append(out, "      "+r)
			}
		}
		return append(out, "", "  ┃  Ask anything…", "  ┃")
	}
	var keys []string
	at, open := 0, false
	env := provider.StartEnv{
		Keys: func(ks ...string) error {
			for _, k := range ks {
				keys = append(keys, k)
				switch k {
				case "l":
					open = true
				case "Down":
					at++
				case "Enter", "Escape":
					open = false
				}
			}
			return nil
		},
		Screen: func() ([]string, error) {
			if !open {
				return []string{"   Alpha probe session           + ", "", "  ┃  Ask anything…"}, nil
			}
			return list(at), nil
		},
	}
	if err := openInTUI(context.Background(), env, created); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keys, " "); got != "C-x l Down Enter" {
		t.Errorf("keys %q", got)
	}
	// A list that does not name the session is left with nothing chosen.
	keys, at = nil, 0
	if err := openInTUI(context.Background(), env, created+5000); err == nil {
		t.Error("a session that is not listed was opened")
	}
	if got := strings.Join(keys, " "); got != "C-x l Escape" {
		t.Errorf("keys %q", got)
	}
	// And one that did not open has nothing typed into it.
	keys = nil
	env.Screen = func() ([]string, error) { return nil, errors.New("no pane") }
	old := startScreenWaitFor(50 * time.Millisecond)
	defer startScreenWaitFor(old)
	if err := openInTUI(context.Background(), env, created); err == nil {
		t.Error("no list, and no error")
	}
	if got := strings.Join(keys, " "); got != "C-x l" {
		t.Errorf("keys %q", got)
	}
	if on, there := listRow([]string{"  ┃  Ask anything…", "      " + label}, label); on || !there {
		t.Errorf("a bar on another line: on %v there %v", on, there)
	}
}
