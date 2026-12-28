package opencode

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
)

// The terminal interface draws a row of tabs on the first line of its
// window, one for each session it has open, then "+":
//
//	Alpha probe session             Issue 157 URL imports for wor +
//
// A title is cut to the width of its tab, and the tab that is shown is in
// bold. A window on a session that does not exist yet (after /new or
// /clear, or just started) shows that as a last tab of its own:
//
//	Alpha probe session             Issue 157 URL imports for wor + New session
//
// The tab of a session that is working has a spinner in front of its
// title, which is not in bold when the title is:
//
//	Alpha probe session             ⠧ Issue 157 URL imports for w +
//
// With no session open at all there is no row, only the logo over the
// prompt. The tabs are the ones of the window's folder in the interface's
// own record, state/latest/tui/tabs.json, in the same order; that record
// names their sessions. It does not say which tab is shown: the screen does.
//
// Read from opencode 2.6.7.
type window struct {
	// known is false when the first line is not a row of tabs and the
	// window is not the empty one either: another view covers it, or the
	// interface has not drawn yet.
	known bool
	// fresh is set when the window shows a session that does not exist yet.
	fresh bool
	// tabs are the labels of the open sessions as drawn, and active the
	// index of the one shown; -1 when fresh.
	tabs   []string
	active int
}

const (
	tabAdd      = "+"
	tabNew      = "+ New session"
	tabClose    = "✕" // drawn over a tab's last character under the pointer
	logoMark    = "█▀▀█ █▀▀█ █▀▀█ █▀▀▄"
	maxTabsFile = 1 << 20
)

var (
	sgrRe  = regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	cellRe = regexp.MustCompile(`\S+(?: \S+)*`)
)

// boldRunes strips the escape sequences from a line and says, for each
// character that is left, whether it is drawn in bold.
func boldRunes(raw string) (text []rune, bold []bool) {
	on := false
	for len(raw) > 0 {
		loc := sgrRe.FindStringSubmatchIndex(raw)
		chunk := raw
		if loc != nil {
			chunk = raw[:loc[0]]
		}
		for _, r := range stripOther(chunk) {
			text, bold = append(text, r), append(bold, on)
		}
		if loc == nil {
			break
		}
		on = sgrBold(raw[loc[2]:loc[3]], on)
		raw = raw[loc[1]:]
	}
	return text, bold
}

var otherEscRe = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// stripOther drops escape sequences that are not colours or styles.
func stripOther(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	return otherEscRe.ReplaceAllString(s, "")
}

// sgrBold applies one list of style parameters to the bold state. The
// numbers that follow 38 and 48 are a colour, not styles: a red of 1 does
// not make text bold.
func sgrBold(params string, on bool) bool {
	if params == "" {
		return false
	}
	ps := strings.FieldsFunc(params, func(r rune) bool { return r == ';' || r == ':' })
	for i := 0; i < len(ps); i++ {
		switch ps[i] {
		case "0":
			on = false
		case "1":
			on = true
		case "22":
			on = false
		case "38", "48", "58":
			if i+1 < len(ps) {
				switch ps[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		}
	}
	return on
}

// readWindow reads what a terminal interface shows from the lines of its
// pane, escape sequences kept.
func readWindow(lines []string) window {
	w := window{active: -1}
	if len(lines) == 0 {
		return w
	}
	text, bold := boldRunes(strings.ReplaceAll(lines[0], "\u00a0", " "))
	row := string(text)
	if strings.TrimSpace(row) == "" {
		// No tabs: the empty window, if the logo is there.
		// It sits in the middle of the window, however tall that is.
		for _, l := range lines {
			if strings.Contains(l, logoMark) {
				w.known, w.fresh = true, true
				break
			}
		}
		return w
	}
	// The row ends in "+", after the last tab, or in "+ New session" when
	// that is what the window shows. A title cut to its tab's width has one
	// space between it and the "+".
	rest := strings.TrimRight(row, " ")
	switch {
	case rest == tabNew || strings.HasSuffix(rest, " "+tabNew):
		w.fresh = true
		rest = strings.TrimSuffix(rest, tabNew)
	case rest == tabAdd || strings.HasSuffix(rest, " "+tabAdd):
		rest = strings.TrimSuffix(rest, tabAdd)
	default:
		return w
	}
	for _, m := range cellRe.FindAllStringIndex(rest, -1) {
		from, to := len([]rune(rest[:m[0]])), len([]rune(rest[:m[1]]))
		for at := from; at < to && at < len(bold) && w.active < 0; at++ {
			if bold[at] {
				w.active = len(w.tabs)
			}
		}
		w.tabs = append(w.tabs, tabTitle(rest[m[0]:m[1]]))
	}
	if w.fresh {
		w.active = -1
	} else if w.active < 0 {
		// Tabs, and none of them marked: not a row that can be gone by.
		return window{active: -1}
	}
	w.known = true
	return w
}

// tabTitle is the part of a drawn tab that is its session's title: without
// the spinner of a session that is working, and without the cross the
// pointer draws over its last character.
func tabTitle(cell string) string {
	cell = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(cell), tabClose))
	if r, n := utf8.DecodeRuneInString(cell); r >= 0x2800 && r <= 0x28ff && strings.HasPrefix(cell[n:], " ") {
		cell = strings.TrimSpace(cell[n:])
	}
	return cell
}

// tabRecord is one tab of the interface's own record.
type tabRecord struct {
	SessionID string `json:"sessionID"`
	Title     string `json:"title"`
}

// readTabs returns the tabs the interface of a process has recorded for a
// folder. A variable so tests can give a process tabs.
var readTabs = func(pid int, dir string) []tabRecord {
	path := tabsFile(pid)
	if path == "" {
		return nil
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTabsFile))
	if err != nil {
		return nil
	}
	var rec struct {
		Cwd map[string]struct {
			Tabs []tabRecord `json:"tabs"`
		} `json:"cwd"`
	}
	if json.Unmarshal(b, &rec) != nil {
		return nil
	}
	return rec.Cwd[dir].Tabs
}

// tabsFile is where the interface of a process keeps its tabs: under its
// own state folder, which a sandbox may have put somewhere only that
// process sees. On Linux the file is read through the process's own view
// of the file system.
func tabsFile(pid int) string {
	if pid <= 0 {
		return ""
	}
	state := proc.EnvValue(pid, "XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		home := proc.EnvValue(pid, "HOME")
		if !filepath.IsAbs(home) {
			return ""
		}
		state = filepath.Join(home, ".local", "state")
	}
	path := filepath.Join(state, "opencode", "latest", "tui", "tabs.json")
	if runtime.GOOS == "linux" {
		return filepath.Join("/proc", strconv.Itoa(pid), "root", path)
	}
	return path
}

// tabLabel is what a tab says for a session: its title, or for one without
// a title when it was made.
func tabLabel(title string, createdMS int64) string {
	if strings.TrimSpace(title) != "" {
		return strings.Join(strings.Fields(title), " ")
	}
	return newSessionLabel(createdMS)
}

// newSessionLabel is how the interface names a session without a title.
func newSessionLabel(createdMS int64) string {
	return "New session - " + time.UnixMilli(createdMS).UTC().Format("2006-01-02T15:04:05.000Z")
}

// shownSession names the session the window of t shows, or "" when that
// cannot be told for certain: by the recorded tabs when they are the ones
// drawn, else by the one session of the folder whose name starts as the
// shown tab does.
func (t *tui) shownSession() string {
	w := t.win
	if !w.known || w.fresh || w.active < 0 || w.active >= len(w.tabs) {
		return ""
	}
	if recs := readTabs(t.pr.PID, t.cwd); len(recs) == len(w.tabs) {
		same := true
		for i, rec := range recs {
			label := rec.Title
			if r := t.all[rec.SessionID]; r != nil && strings.TrimSpace(label) == "" {
				label = tabLabel(r.Title, r.Created)
			}
			if !strings.HasPrefix(strings.Join(strings.Fields(label), " "), w.tabs[i]) {
				same = false
				break
			}
		}
		if same && sessionID.MatchString(recs[w.active].SessionID) {
			return recs[w.active].SessionID
		}
	}
	shown, found := w.tabs[w.active], ""
	if shown == "" {
		return ""
	}
	for _, r := range t.order {
		if r.ParentID != "" || !(r.Dir == t.cwd || containsString(r.From, t.cwd)) {
			continue
		}
		if strings.HasPrefix(tabLabel(r.Title, r.Created), shown) {
			if found != "" {
				return "" // two sessions start alike: not certain
			}
			found = r.ID
		}
	}
	return found
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
