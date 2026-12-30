// Package term is what the daemon needs from a terminal it can drive: list
// the panes and the processes they host, read a pane's screen, type into it,
// start sessions and tabs, and close them. tmux and Crabitty each implement
// Backend; Mux routes a call to the backend that owns the pane.
package term

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// Pane is one pane of a terminal session and the process it hosts.
type Pane struct {
	// Backend is the name of the terminal the pane belongs to.
	Backend string `json:"backend"`
	// PaneID names the pane on the wire and in every call of this package:
	// "%12" for tmux, "c%12" for Crabitty. The two never collide.
	PaneID string `json:"pane_id"`
	// SessionName is the session's name; SessionID is what the terminal
	// itself calls the session ("$3"), which stays the same when the
	// session is renamed.
	SessionName string `json:"session_name"`
	SessionID   string `json:"session_id,omitempty"`
	// TabID names the tab (a tmux window) the pane is in, WindowName is the
	// tab's name, and WindowIndex and PaneIndex are their positions.
	TabID       string `json:"tab_id,omitempty"`
	WindowName  string `json:"window_name"`
	WindowIndex int    `json:"window_index"`
	PaneIndex   int    `json:"pane_index"`
	PID         int    `json:"pid"` // the pane's shell or command
	Path        string `json:"path"`
	Command     string `json:"command"`
	Title       string `json:"title,omitempty"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	// Dead is true when the pane's program exited and the terminal kept the
	// pane with its last screen. Such a pane has no pid.
	Dead bool `json:"dead"`
	// Attached counts the people looking at the pane's session: terminal
	// windows and clients, never programs that read or type.
	Attached int `json:"attached"`
	// SizePinned is set while the session keeps one size whoever looks at
	// it (see Unpinner).
	SizePinned bool `json:"size_pinned,omitempty"`
}

// Screen is a captured pane with cursor position.
type Screen struct {
	Lines   []string `json:"lines"` // with ANSI SGR sequences
	CursorX int      `json:"cursor_x"`
	CursorY int      `json:"cursor_y"`
	Width   int      `json:"width"`
	Height  int      `json:"height"`
	// InMode is true when the pane is in copy mode (scrolled back).
	InMode bool `json:"in_mode"`
}

// Scope is how much a close takes: the pane, the tab that holds it (with
// its other panes), or the whole session.
type Scope string

const (
	ScopePane    Scope = "pane"
	ScopeTab     Scope = "tab"
	ScopeSession Scope = "session"
)

// ValidScope reports whether s is one of the three scopes.
func ValidScope(s Scope) bool { return s == ScopePane || s == ScopeTab || s == ScopeSession }

// ErrNoServer is returned when a terminal is installed but nothing of it
// runs: no tmux server, no Crabitty session service.
var ErrNoServer = errors.New("terminal: nothing running")

// ErrNotFound is returned when the pane, tab or session named is gone.
var ErrNotFound = errors.New("terminal: no such pane or session")

// ErrNoBackend is returned for a pane id no terminal of this daemon owns.
var ErrNoBackend = errors.New("terminal: no terminal for this pane")

// Backend is one terminal the daemon can drive. Panes are named by their
// PaneID and sessions by their name, both as ListPanes gives them.
type Backend interface {
	// Name is the terminal's name: "tmux", "crabitty".
	Name() string
	// Owns reports whether a pane id has this terminal's form.
	Owns(paneID string) bool
	// Available reports whether the terminal can be used on this machine.
	Available(ctx context.Context) bool
	// ListPanes lists every pane, the dead ones included. It returns
	// ErrNoServer when the terminal is installed but nothing of it runs.
	ListPanes(ctx context.Context) ([]Pane, error)
	// Capture returns the visible screen plus up to scrollback rows above it.
	Capture(ctx context.Context, paneID string, scrollback int) (*Screen, error)
	// SendText types text as it is, as one paste when it has several lines,
	// and presses Enter after it when enter is set.
	SendText(ctx context.Context, paneID, text string, enter bool) error
	// SendKeys presses keys by name (see CheckKeys) in order.
	SendKeys(ctx context.Context, paneID string, keys []string) error
	// NewSession starts a session nobody is looking at, running argv in dir,
	// and returns its pane. tab names the session's one tab; empty leaves
	// the name to the terminal.
	NewSession(ctx context.Context, name, tab, dir string, argv []string) (string, error)
	// NewTab opens a tab named name in a session, without showing it to
	// anyone looking at the session, and returns its pane.
	NewTab(ctx context.Context, session, name, dir string, argv []string) (string, error)
	// TabName returns the name of the tab that holds the pane.
	TabName(ctx context.Context, paneID string) (string, error)
	// Close closes the pane, its tab or its session.
	Close(ctx context.Context, paneID string, scope Scope) error
	// CloseSession closes the session of that exact name.
	CloseSession(ctx context.Context, name string) error
	// Attached reports whether a person is looking at the session, so could
	// answer a prompt there. Unknown counts as attached.
	Attached(ctx context.Context, session string) bool
	// Resize sets the size of the pane's tab.
	Resize(ctx context.Context, paneID string, cols, rows int) error
}

// SecretSender is implemented by a terminal that can type a secret (a
// password a program in the pane is waiting for) so that it is never an
// argument of a process: the arguments of every process are readable by
// every user of the machine for as long as it runs.
type SecretSender interface {
	// SendSecret types text, one line, and presses Enter.
	SendSecret(ctx context.Context, paneID, text string) error
}

// MaxSecret is the most a secret typed into a pane may be.
const MaxSecret = 1024

// CheckSecret reports whether text can be typed as a secret: one line of
// printable characters, not empty and not longer than MaxSecret.
func CheckSecret(text string) error {
	if text == "" {
		return errors.New("nothing to type")
	}
	if len(text) > MaxSecret {
		return errors.New("too long")
	}
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return errors.New("one line of text only")
		}
	}
	return nil
}

// Follower is implemented by a terminal that can report a pane's screen
// whenever it changes, which costs less than asking for it over and over.
type Follower interface {
	// Follow calls each with the screen of every pane of panes as it is at
	// the start and after every change, with up to scrollback rows above
	// it, until ctx is done. It returns earlier when the terminal stops
	// following: every pane is gone, or it refuses.
	Follow(ctx context.Context, panes []string, scrollback int, each func(paneID string, s *Screen)) error
}

// Unpinner is implemented by a terminal whose new sessions keep the size
// they were started at whoever looks at them. Unpin lets the session take
// the size of the window a person attached.
type Unpinner interface {
	Unpin(ctx context.Context, sessionID string) error
}

var paneIDRe = regexp.MustCompile(`^c?%[0-9]{1,10}$`)
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// ValidPaneID reports whether s has the form of a pane id of any terminal.
func ValidPaneID(s string) bool { return paneIDRe.MatchString(s) }

// ValidName reports whether s can name a session or a tab the daemon makes.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// MaxText is the most text one SendText takes.
const MaxText = 256 * 1024

// namedKeys are the only keys a client may press by name.
var namedKeys = map[string]bool{
	"Enter": true, "Escape": true, "Tab": true, "BTab": true, "Space": true, "BSpace": true,
	"Up": true, "Down": true, "Left": true, "Right": true, "Home": true, "End": true,
	"PageUp": true, "PageDown": true, "DC": true, "IC": true,
	"C-c": true, "C-d": true, "C-u": true, "C-l": true, "C-r": true, "C-a": true, "C-e": true,
	"C-k": true, "C-w": true, "C-z": true, "C-o": true, "C-t": true, "C-b": true, "C-g": true,
	"C-x": true, "C-p": true, "C-n": true,
	"M-Enter": true, "S-Enter": true, "C-Enter": true,
	"F1": true, "F2": true, "F3": true, "F4": true, "F5": true, "F6": true, "F7": true, "F8": true,
}

// NamedKey reports whether k is a key pressed by name.
func NamedKey(k string) bool { return namedKeys[k] }

// LiteralKey reports whether k is one printable character typed as it is.
func LiteralKey(k string) bool { return len([]rune(k)) == 1 && k[0] >= 0x20 && k != ";" }

// CheckKeys reports whether keys may be pressed: 1 to 32 of them, each a
// named key or one printable character.
func CheckKeys(keys []string) error {
	if len(keys) == 0 || len(keys) > 32 {
		return errors.New("1..32 keys")
	}
	for _, k := range keys {
		if !NamedKey(k) && !LiteralKey(k) {
			return fmt.Errorf("key %q not allowed", k)
		}
	}
	return nil
}

// CheckSize reports whether a pane may be given this size.
func CheckSize(cols, rows int) error {
	if cols < 20 || cols > 400 || rows < 5 || rows > 200 {
		return errors.New("size out of range")
	}
	return nil
}

// KeepSGR returns s with nothing in it a terminal acts on but SGR sequences
// (colours and styles): any other escape sequence loses its escape
// character, and other control characters but the tab are dropped. Screen
// rows are what a program in a pane chose to print.
func KeepSGR(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 && c != '\t' || c == 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == 0x1b:
			if n := sgrLen(s[i:]); n > 0 {
				b = append(b, s[i:i+n]...)
				i += n - 1
			}
		case c < 0x20 && c != '\t', c == 0x7f:
		default:
			b = append(b, c)
		}
	}
	return string(b)
}

// sgrLen returns the length of the SGR sequence s starts with (ESC [
// numbers, ';' and ':' m), or 0.
func sgrLen(s string) int {
	if len(s) < 3 || s[0] != 0x1b || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s) && i < 64; i++ {
		c := s[i]
		switch {
		case c == 'm':
			return i + 1
		case c >= '0' && c <= '9', c == ';', c == ':':
		default:
			return 0
		}
	}
	return 0
}
