// Package crabitty drives the Crabitty terminal as a term.Backend. In
// Crabitty every window, tab and split is a session of a background session
// service, and the crabitty command reads, types into, starts and closes
// them. Every call runs that command with a fixed argv and reads its --json
// answer; text for a pane is never interpreted by a shell.
package crabitty

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// Name is the terminal's name.
const Name = "crabitty"

// needed are the features of the crabitty command this backend cannot work
// without. A command that lacks one is an older Crabitty.
var needed = []string{"target.bare_id", "target.id", "target.exact", "kill.pane", "new.json", "new.size", "new.on_exit", "new_tab", "ls.pane_facts", "ls.tab_name", "capture.styled", "capture.history", "send.keys"}

// Client wraps the crabitty command.
type Client struct {
	Binary string
	// Env is added to the environment of every command (tests point it at a
	// session service of their own).
	Env []string

	mu     sync.Mutex
	feat   map[string]bool
	featAt time.Time
	// older is set while the session service that runs is older than the
	// command and cannot do what this backend asks of it.
	older bool
}

var _ term.Backend = (*Client)(nil)
var _ term.Follower = (*Client)(nil)
var _ term.Unpinner = (*Client)(nil)

// ErrOlderService is returned while the session service that runs is older
// than the crabitty command; it is replaced when Crabitty is restarted.
var ErrOlderService = errors.New("crabitty: the session service that runs is older than the command; restart Crabitty")

var wireIDRe = regexp.MustCompile(`^c%[0-9]{1,10}$`)
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Name implements term.Backend.
func (c *Client) Name() string { return Name }

// Owns implements term.Backend: Crabitty pane ids are written "c%12", so
// they never collide with tmux's "%12".
func (c *Client) Owns(paneID string) bool { return wireIDRe.MatchString(paneID) }

// native turns a wire pane id into the "%12" the command takes.
func native(paneID string) (string, error) {
	if !wireIDRe.MatchString(paneID) {
		return "", errors.New("crabitty: invalid pane id")
	}
	return paneID[1:], nil
}

func wire(pane int64) string { return "c%" + strconv.FormatInt(pane, 10) }

func (c *Client) bin() string {
	if c.Binary == "" {
		return "crabitty"
	}
	return c.Binary
}

// cmdError is a failed command: its exit status and, when it printed one,
// the error object's name and sentence.
type cmdError struct {
	Sub     string
	Status  int
	Name    string
	Message string
}

func (e *cmdError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = "exit status " + strconv.Itoa(e.Status)
	}
	return "crabitty " + e.Sub + ": " + msg
}

// Is maps the command's exit statuses to the errors callers test for.
func (e *cmdError) Is(target error) bool {
	switch target {
	case term.ErrNoServer:
		return e.Status == 4
	case term.ErrNotFound:
		return e.Status == 3
	case ErrOlderService:
		return e.Status == 5
	}
	return false
}

// limited reports whether the service refused for a limit (too many
// programs or streams connected), which passes.
func limited(err error) bool {
	var ce *cmdError
	return errors.As(err, &ce) && ce.Status == 7
}

// run runs one command and returns its standard output.
func (c *Client) run(ctx context.Context, timeout time.Duration, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), nil
	}
	ce := &cmdError{Sub: args[0], Status: -1}
	var xe *exec.ExitError
	if errors.As(err, &xe) {
		ce.Status = xe.ExitCode()
	}
	// With --json a failure prints {"v":1,"error":{name,message}} on
	// standard output; otherwise the sentence is on standard error.
	var eo struct {
		Error struct {
			Name    string `json:"name"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &eo) == nil && eo.Error.Name != "" {
		ce.Name, ce.Message = eo.Error.Name, eo.Error.Message
	} else if msg := firstLine(errb.String()); msg != "" {
		ce.Message = strings.TrimPrefix(msg, "crabitty: ")
	} else if ce.Status < 0 {
		ce.Message = err.Error()
	}
	return out.Bytes(), ce
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

const callTimeout = 10 * time.Second

// features asks the command what it can do. The answer comes from a table
// built into the command and never connects to anything; it is kept for a
// minute, a failure for a quarter of one.
func (c *Client) features(ctx context.Context) map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := time.Minute
	if len(c.feat) == 0 {
		keep = 15 * time.Second
	}
	if !c.featAt.IsZero() && time.Since(c.featAt) < keep {
		return c.feat
	}
	c.feat, c.featAt = map[string]bool{}, time.Now()
	out, err := c.run(ctx, callTimeout, nil, "features", "--json")
	if err != nil {
		return c.feat
	}
	var f struct {
		Features []string `json:"features"`
	}
	if json.Unmarshal(out, &f) != nil {
		return c.feat
	}
	for _, name := range f.Features {
		c.feat[name] = true
	}
	return c.feat
}

// Available reports whether the crabitty command is installed and new
// enough, and the session service that runs (if one does) is too.
func (c *Client) Available(ctx context.Context) bool {
	f := c.features(ctx)
	for _, n := range needed {
		if !f[n] {
			return false
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.older
}

// Why says in a sentence why the backend is not available, or "".
func (c *Client) Why(ctx context.Context) string {
	f := c.features(ctx)
	if len(f) == 0 {
		return "the crabitty command was not found, or is older than `crabitty features`"
	}
	for _, n := range needed {
		if !f[n] {
			return "this Crabitty is too old (it lacks " + n + ")"
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.older {
		return "the Crabitty session service that runs is older than the command; restart Crabitty"
	}
	return ""
}

// lsAnswer is what `ls --json --panes` prints. Keys it does not name are
// ignored, as the command's contract asks.
type lsAnswer struct {
	Sessions []lsSession `json:"sessions"`
	Service  *struct {
		Automation bool `json:"automation"`
	} `json:"service"`
}

type lsSession struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Policy    string  `json:"policy"`
	Clients   int     `json:"clients"`
	Dormant   bool    `json:"dormant"`
	Positions []lsPos `json:"positions"`
}

type lsPos struct {
	Tab     int     `json:"tab"`
	Pane    int     `json:"pane"`
	TabID   int64   `json:"tab_id"`
	ID      int64   `json:"id"`
	PID     *int    `json:"pid"`
	Cwd     *string `json:"cwd"`
	Program *string `json:"program"`
	Title   string  `json:"title"`
	TabName *string `json:"tab_name"`
	Exited  bool    `json:"exited"`
	Held    bool    `json:"held"`
	Cols    int     `json:"cols"`
	Rows    int     `json:"rows"`
}

// ls lists the sessions of the service. It never starts the service: with
// none running it returns term.ErrNoServer.
func (c *Client) ls(ctx context.Context) (*lsAnswer, error) {
	out, err := c.run(ctx, callTimeout, nil, "ls", "--json", "--panes")
	if err != nil {
		if errors.Is(err, term.ErrNoServer) {
			c.setOlder(false)
			return nil, term.ErrNoServer
		}
		return nil, err
	}
	var a lsAnswer
	if err := json.Unmarshal(out, &a); err != nil {
		return nil, fmt.Errorf("crabitty ls: unreadable answer: %w", err)
	}
	if a.Service == nil || !a.Service.Automation {
		c.setOlder(true)
		return nil, ErrOlderService
	}
	c.setOlder(false)
	return &a, nil
}

func (c *Client) setOlder(v bool) {
	c.mu.Lock()
	c.older = v
	c.mu.Unlock()
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

// ListPanes lists the panes of every running session. A pane whose program
// ended and was kept is listed with Dead set and no pid.
func (c *Client) ListPanes(ctx context.Context) ([]term.Pane, error) {
	a, err := c.ls(ctx)
	if err != nil {
		return nil, err
	}
	var panes []term.Pane
	for _, s := range a.Sessions {
		if s.Dormant {
			continue
		}
		for _, p := range s.Positions {
			tp := term.Pane{
				Backend:     Name,
				PaneID:      wire(p.ID),
				SessionName: s.Name,
				SessionID:   "$" + strconv.FormatInt(s.ID, 10),
				TabID:       "@" + strconv.FormatInt(p.TabID, 10),
				WindowName:  deref(p.TabName),
				WindowIndex: p.Tab,
				PaneIndex:   p.Pane,
				PID:         deref(p.PID),
				Path:        deref(p.Cwd),
				Command:     deref(p.Program),
				Title:       p.Title,
				Width:       p.Cols,
				Height:      p.Rows,
				Dead:        p.Exited,
				Attached:    s.Clients,
				SizePinned:  strings.HasPrefix(s.Policy, "fixed:"),
			}
			if tp.Dead || tp.PID <= 0 {
				tp.Dead, tp.PID = true, 0
			}
			panes = append(panes, tp)
		}
	}
	return panes, nil
}

// find returns the session and position of a pane as the service lists
// them now.
func (c *Client) find(ctx context.Context, paneID string) (lsSession, lsPos, error) {
	if !wireIDRe.MatchString(paneID) {
		return lsSession{}, lsPos{}, errors.New("crabitty: invalid pane id")
	}
	a, err := c.ls(ctx)
	if err != nil {
		if errors.Is(err, term.ErrNoServer) {
			return lsSession{}, lsPos{}, term.ErrNotFound
		}
		return lsSession{}, lsPos{}, err
	}
	for _, s := range a.Sessions {
		for _, p := range s.Positions {
			if wire(p.ID) == paneID {
				return s, p, nil
			}
		}
	}
	return lsSession{}, lsPos{}, term.ErrNotFound
}

// TabName returns the name of the tab that holds the pane: the tab's own
// name, or the session's for a tab that has none. A session the daemon
// starts cannot name its first tab, so the session's name stands for it.
func (c *Client) TabName(ctx context.Context, paneID string) (string, error) {
	s, p, err := c.find(ctx, paneID)
	if err != nil {
		return "", err
	}
	if n := deref(p.TabName); n != "" {
		return n, nil
	}
	return s.Name, nil
}

// frame is the part of a capture, and of a stream's screen frame, that
// makes a Screen.
type frame struct {
	Size struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	} `json:"size"`
	Cursor struct {
		Col       int `json:"col"`
		ScreenRow int `json:"screen_row"`
	} `json:"cursor"`
	Rows    []row `json:"rows"`
	History []row `json:"history"`
}

type row struct {
	Text string `json:"text"`
	Ansi string `json:"ansi"`
}

func lines(rows []row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		if r.Text == "" {
			continue
		}
		out[i] = term.KeepSGR(r.Ansi)
		if r.Ansi == "" {
			out[i] = term.KeepSGR(r.Text)
		}
	}
	return out
}

// screen makes a Screen of history rows followed by the screen's own, with
// the blank rows below the last line of text left off, as tmux prints a
// capture. The cursor is counted from the top of the screen.
func screen(f *frame, history []string) *term.Screen {
	rows := lines(f.Rows)
	for len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	all := make([]string, 0, len(history)+len(rows))
	all = append(all, history...)
	all = append(all, rows...)
	if len(all) == 0 {
		all = []string{""}
	}
	return &term.Screen{Lines: all, CursorX: f.Cursor.Col, CursorY: f.Cursor.ScreenRow, Width: f.Size.Cols, Height: f.Size.Rows}
}

func clampHistory(n int) int {
	if n < 0 {
		return 200
	}
	if n > 2000 {
		return 2000
	}
	return n
}

// capture reads a pane's screen and up to history rows above it.
func (c *Client) capture(ctx context.Context, id string, history int) (*frame, error) {
	args := []string{"capture", "-t", id, "--json", "--styled", "--screen"}
	if history > 0 {
		args = append(args, "--history", strconv.Itoa(history))
	}
	out, err := c.run(ctx, callTimeout, nil, args...)
	if err != nil {
		return nil, err
	}
	var f frame
	if err := json.Unmarshal(out, &f); err != nil {
		return nil, fmt.Errorf("crabitty capture: unreadable answer: %w", err)
	}
	return &f, nil
}

// Capture returns the visible screen plus up to scrollback rows above it.
func (c *Client) Capture(ctx context.Context, paneID string, scrollback int) (*term.Screen, error) {
	id, err := native(paneID)
	if err != nil {
		return nil, err
	}
	f, err := c.capture(ctx, id, clampHistory(scrollback))
	if err != nil {
		return nil, err
	}
	return screen(f, lines(f.History)), nil
}

// typedMax is the most text sent as typed characters in one call; more
// goes as a paste, which the command reads from standard input.
const typedMax = 32 * 1024

// enterPause and pastePause are how long typed or pasted text needs to
// settle in an agent's interface before Enter.
var enterPause = 120 * time.Millisecond
var pastePause = 80 * time.Millisecond

// SendText types text into the pane as literal characters. Text of several
// lines goes as one paste, bracketed when the program asked for that, so an
// agent's interface takes it as one message. When enter is true Enter is
// pressed after it.
func (c *Client) SendText(ctx context.Context, paneID, text string, enter bool) error {
	id, err := native(paneID)
	if err != nil {
		return err
	}
	if len(text) > term.MaxText {
		return errors.New("crabitty: input too large")
	}
	pause := enterPause
	switch {
	case text == "":
	case strings.ContainsAny(text, "\n\r") || len(text) > typedMax:
		if _, err := c.run(ctx, callTimeout, []byte(text), "send", "-t", id, "--json", "--paste", "-"); err != nil {
			return err
		}
		pause = pastePause
	default:
		if err := c.typed(ctx, id, text); err != nil {
			return err
		}
	}
	if !enter {
		return nil
	}
	if text != "" {
		time.Sleep(pause)
	}
	_, err = c.run(ctx, callTimeout, nil, "send", "-t", id, "--json", "--key", "Enter")
	return err
}

// SendSecret implements term.SecretSender. The secret reaches Crabitty on
// its standard input, as a paste: typed the usual way it would be an
// argument of the command, which every user of the machine can read while
// it runs.
func (c *Client) SendSecret(ctx context.Context, paneID, text string) error {
	id, err := native(paneID)
	if err != nil {
		return err
	}
	if err := term.CheckSecret(text); err != nil {
		return err
	}
	if _, err := c.run(ctx, callTimeout, []byte(text), "send", "-t", id, "--json", "--paste", "-"); err != nil {
		return err
	}
	time.Sleep(pastePause)
	_, err = c.run(ctx, callTimeout, nil, "send", "-t", id, "--json", "--key", "Enter")
	return err
}

// typed types one line of text. A lone "-" would be read as "standard
// input", so it goes as its byte.
func (c *Client) typed(ctx context.Context, id, text string) error {
	if text == "-" {
		_, err := c.run(ctx, callTimeout, nil, "send", "-t", id, "--json", "--hex", "2d")
		return err
	}
	_, err := c.run(ctx, callTimeout, nil, "send", "-t", id, "--json", "--", text)
	return err
}

// SendKeys presses named keys (Enter, Escape, Up, C-c, ...) or single
// printable characters in order. The names are the ones tmux uses, which
// Crabitty takes too and encodes for the pane's keyboard mode. Characters
// are typed as text, so none is read as a key name or an option.
func (c *Client) SendKeys(ctx context.Context, paneID string, keys []string) error {
	id, err := native(paneID)
	if err != nil {
		return err
	}
	if err := term.CheckKeys(keys); err != nil {
		return fmt.Errorf("crabitty: %w", err)
	}
	for i := 0; i < len(keys); {
		j := i
		if term.NamedKey(keys[i]) {
			for j < len(keys) && term.NamedKey(keys[j]) {
				j++
			}
			args := append([]string{"send", "-t", id, "--json", "--key"}, keys[i:j]...)
			if _, err := c.run(ctx, callTimeout, nil, args...); err != nil {
				return err
			}
		} else {
			for j < len(keys) && !term.NamedKey(keys[j]) {
				j++
			}
			if err := c.typed(ctx, id, strings.Join(keys[i:j], "")); err != nil {
				return err
			}
		}
		i = j
	}
	return nil
}

// created is what new, new-tab and split print.
type created struct {
	Pane int64 `json:"pane"`
}

func checkArgv(argv []string) error {
	if len(argv) == 0 {
		return errors.New("crabitty: empty command")
	}
	if len(argv) > 256 {
		return errors.New("crabitty: command too long")
	}
	return nil
}

// NewSession starts a session nobody is looking at, running argv in dir,
// and returns its pane. The session starts 220 columns by 60 rows and keeps
// that size until Unpin; a program that ends keeps its pane, so its last
// screen can still be read. Crabitty has no way to name a new session's
// first tab, so tab is not used: TabName answers with the session's name.
func (c *Client) NewSession(ctx context.Context, name, tab, dir string, argv []string) (string, error) {
	if !nameRe.MatchString(name) {
		return "", errors.New("crabitty: invalid session name")
	}
	if err := checkArgv(argv); err != nil {
		return "", err
	}
	args := []string{"new", "-d", "--json", "-s", name, "--size", "220x60", "--on-exit", "hold", "-c", dir, "--"}
	args = append(args, argv...)
	return c.create(ctx, args)
}

// NewTab opens a tab named name in the session of that exact name, without
// showing it to anyone looking at the session, and returns its pane.
func (c *Client) NewTab(ctx context.Context, session, name, dir string, argv []string) (string, error) {
	if !nameRe.MatchString(session) {
		return "", errors.New("crabitty: invalid session name")
	}
	if !nameRe.MatchString(name) {
		return "", errors.New("crabitty: invalid tab name")
	}
	if err := checkArgv(argv); err != nil {
		return "", err
	}
	args := []string{"new-tab", "-t", "=" + session, "-d", "--title", name, "-c", dir, "--json", "--"}
	args = append(args, argv...)
	return c.create(ctx, args)
}

func (c *Client) create(ctx context.Context, args []string) (string, error) {
	// The first new starts the session service, which can take a moment.
	out, err := c.run(ctx, 30*time.Second, nil, args...)
	if err != nil {
		return "", err
	}
	var cr created
	if err := json.Unmarshal(out, &cr); err != nil || cr.Pane <= 0 {
		return "", fmt.Errorf("crabitty %s: unexpected answer %q", args[0], firstLine(string(out)))
	}
	return wire(cr.Pane), nil
}

// grace is how long a close gives the programs of what it closes to end on
// the hang-up before the service ends them.
const grace = 2 * time.Second

// kill closes target, which is a pane, tab or session in the command's own
// form. Where the service can, it ends programs that ignore the hang-up.
func (c *Client) kill(ctx context.Context, target string) error {
	args := []string{"kill", "-t", target, "-y", "--json"}
	timeout := callTimeout
	if runtime.GOOS == "linux" && c.features(ctx)["kill.grace"] {
		args = append(args, "--grace", strconv.Itoa(int(grace/time.Second))+"s")
		timeout = grace + 65*time.Second
	}
	_, err := c.run(ctx, timeout, nil, args...)
	if err != nil && (errors.Is(err, term.ErrNotFound) || errors.Is(err, term.ErrNoServer)) {
		return term.ErrNotFound
	}
	return err
}

// Close closes the pane, the tab that holds it, or its whole session. The
// tab and the session are named by the ids the service lists for the pane
// now, never by name.
func (c *Client) Close(ctx context.Context, paneID string, scope term.Scope) error {
	id, err := native(paneID)
	if err != nil {
		return err
	}
	switch scope {
	case term.ScopePane:
		return c.kill(ctx, id)
	case term.ScopeTab, term.ScopeSession:
		s, p, err := c.find(ctx, paneID)
		if err != nil {
			return err
		}
		if scope == term.ScopeTab {
			return c.kill(ctx, "@"+strconv.FormatInt(p.TabID, 10))
		}
		return c.kill(ctx, "$"+strconv.FormatInt(s.ID, 10))
	}
	return errors.New("crabitty: unknown scope")
}

// CloseSession closes the session of that exact name.
func (c *Client) CloseSession(ctx context.Context, name string) error {
	if !nameRe.MatchString(name) {
		return errors.New("crabitty: invalid session name")
	}
	return c.kill(ctx, "="+name)
}

// Attached reports whether a window or terminal client is attached to the
// session of that name, so a person could answer a prompt there. Programs
// that read or type are never counted. Unknown counts as attached.
func (c *Client) Attached(ctx context.Context, name string) bool {
	a, err := c.ls(ctx)
	if err != nil {
		return true
	}
	for _, s := range a.Sessions {
		if s.Name == name {
			return s.Clients > 0
		}
	}
	return true
}

// Resize sets the size of the pane's session and keeps it there. A Crabitty
// tab has no size of its own: the whole session takes it.
func (c *Client) Resize(ctx context.Context, paneID string, cols, rows int) error {
	if err := term.CheckSize(cols, rows); err != nil {
		return fmt.Errorf("crabitty: %w", err)
	}
	s, _, err := c.find(ctx, paneID)
	if err != nil {
		return err
	}
	_, err = c.run(ctx, callTimeout, nil, "resize-policy", "-t", "$"+strconv.FormatInt(s.ID, 10), fmt.Sprintf("fixed:%dx%d", cols, rows))
	return err
}

var sessionIDRe = regexp.MustCompile(`^\$[0-9]{1,18}$`)

// Unpin implements term.Unpinner: the session follows the smallest window
// attached to it again, instead of the size it was started at.
func (c *Client) Unpin(ctx context.Context, sessionID string) error {
	if !sessionIDRe.MatchString(sessionID) {
		return errors.New("crabitty: invalid session id")
	}
	_, err := c.run(ctx, callTimeout, nil, "resize-policy", "-t", sessionID, "smallest")
	return err
}
