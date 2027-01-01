// Package tmux drives tmux as a term.Backend: pane discovery, literal input,
// key presses, screen capture, session spawning and closing. Every call
// shells out to the tmux binary with a fixed argv; user text is never
// interpreted by a shell.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// Name is the terminal's name.
const Name = "tmux"

// Client wraps the tmux binary.
type Client struct {
	Binary string
	// extraArgs are inserted before every command (tests use -L <socket>).
	extraArgs []string
}

var paneIDRe = regexp.MustCompile(`^%[0-9]{1,8}$`)
var sessionNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// ValidPaneID reports whether s looks like a tmux pane id.
func ValidPaneID(s string) bool { return paneIDRe.MatchString(s) }

var _ term.Backend = (*Client)(nil)

// Name implements term.Backend.
func (c *Client) Name() string { return Name }

// Owns implements term.Backend: tmux pane ids are "%12".
func (c *Client) Owns(paneID string) bool { return ValidPaneID(paneID) }

func (c *Client) bin() string {
	if c.Binary == "" {
		return "tmux"
	}
	return c.Binary
}

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	return c.runIn(ctx, nil, args...)
}

// runIn runs tmux with stdin on its standard input, when there is any.
func (c *Client) runIn(ctx context.Context, stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	full := append(append([]string{}, c.extraArgs...), args...)
	cmd := exec.CommandContext(ctx, c.bin(), full...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("tmux %s: %s", args[0], msg)
	}
	return out.String(), nil
}

// Available reports whether tmux is runnable.
func (c *Client) Available(ctx context.Context) bool {
	_, err := c.run(ctx, "-V")
	return err == nil
}

// Version returns the tmux version string.
func (c *Client) Version(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "-V")
	return strings.TrimSpace(out), err
}

// ErrNoServer is returned when tmux has no running server (no sessions).
var ErrNoServer = term.ErrNoServer

// The window name comes last because it is the only free-form field; a tab
// inside it stays part of the name.
const paneFormat = "#{session_name}\t#{window_index}\t#{pane_index}\t#{pane_id}\t#{pane_pid}\t#{pane_current_path}\t#{pane_current_command}\t#{pane_tty}\t#{pane_width}\t#{pane_height}\t#{pane_dead}\t#{session_id}\t#{window_id}\t#{session_attached}\t#{window_name}"

// ListPanes lists every pane on the server. A dead pane (a finished program
// kept on screen) is listed with Dead set and no pid; a caller that maps
// processes to panes must skip it, since a pid of zero would make every
// process on the machine look like the pane's child.
func (c *Client) ListPanes(ctx context.Context) ([]term.Pane, error) {
	out, err := c.run(ctx, "list-panes", "-a", "-F", paneFormat)
	if err != nil {
		if isNoServer(err) {
			return nil, ErrNoServer
		}
		return nil, err
	}
	return parsePanes(out), nil
}

// parsePanes parses list-panes output in paneFormat.
func parsePanes(out string) []term.Pane {
	var panes []term.Pane
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if l == "" {
			continue
		}
		f := strings.SplitN(l, "\t", 15)
		if len(f) < 10 || !ValidPaneID(f[3]) {
			continue
		}
		p := term.Pane{Backend: Name, SessionName: f[0], SessionID: f[0], PaneID: f[3], Path: f[5], Command: f[6]}
		p.WindowIndex, _ = strconv.Atoi(f[1])
		p.PaneIndex, _ = strconv.Atoi(f[2])
		p.PID, _ = strconv.Atoi(f[4])
		p.Width, _ = strconv.Atoi(f[8])
		p.Height, _ = strconv.Atoi(f[9])
		if len(f) > 10 {
			p.Dead = f[10] == "1"
		}
		if len(f) > 14 {
			p.SessionID, p.TabID = f[11], f[12]
			p.Attached, _ = strconv.Atoi(f[13])
			p.WindowName = f[14]
		}
		if p.Dead || p.PID <= 0 {
			p.Dead, p.PID = true, 0
		}
		panes = append(panes, p)
	}
	return panes
}

// TabName returns the name of the window that holds the pane.
func (c *Client) TabName(ctx context.Context, paneID string) (string, error) {
	if !ValidPaneID(paneID) {
		return "", errors.New("tmux: invalid pane id")
	}
	out, err := c.run(ctx, "display-message", "-p", "-t", paneID, "#{window_name}")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\n"), nil
}

// SendText types text into the pane as literal characters. Multi-line text
// goes through a tmux buffer with bracketed paste so the TUI treats it as one
// paste. When enter is true a final Enter key is sent.
func (c *Client) SendText(ctx context.Context, paneID, text string, enter bool) error {
	if !ValidPaneID(paneID) {
		return errors.New("tmux: invalid pane id")
	}
	if len(text) > term.MaxText {
		return errors.New("tmux: input too large")
	}
	if strings.ContainsAny(text, "\n\r") {
		buf := "porthole-" + strings.TrimPrefix(paneID, "%")
		if _, err := c.run(ctx, "set-buffer", "-b", buf, "--", text); err != nil {
			return err
		}
		if _, err := c.run(ctx, "paste-buffer", "-d", "-p", "-b", buf, "-t", paneID); err != nil {
			return err
		}
	} else if text != "" {
		if _, err := c.run(ctx, "send-keys", "-t", paneID, "-l", "--", text); err != nil {
			return err
		}
		if enter {
			time.Sleep(enterPause)
		}
	}
	if enter {
		// Give the TUI a moment to ingest the paste before Enter.
		if strings.ContainsAny(text, "\n\r") {
			time.Sleep(80 * time.Millisecond)
		}
		_, err := c.run(ctx, "send-keys", "-t", paneID, "Enter")
		return err
	}
	return nil
}

// SendSecret implements term.SecretSender. The secret reaches tmux on its
// standard input, into a buffer that is pasted and deleted in one step:
// "send-keys" would carry it as an argument, which every user of the
// machine can read while the command runs.
func (c *Client) SendSecret(ctx context.Context, paneID, text string) error {
	if !ValidPaneID(paneID) {
		return errors.New("tmux: invalid pane id")
	}
	if err := term.CheckSecret(text); err != nil {
		return err
	}
	buf := "porthole-s-" + strings.TrimPrefix(paneID, "%")
	if _, err := c.runIn(ctx, []byte(text), "load-buffer", "-b", buf, "-"); err != nil {
		return err
	}
	if _, err := c.run(ctx, "paste-buffer", "-d", "-b", buf, "-t", paneID); err != nil {
		// Not pasted, so not deleted either: it must not stay. The
		// caller's time may be what ran out, so this does not depend on it.
		_, _ = c.run(context.Background(), "delete-buffer", "-b", buf)
		return err
	}
	time.Sleep(enterPause)
	_, err := c.run(ctx, "send-keys", "-t", paneID, "Enter")
	return err
}

// enterPause is how long typed text needs to settle in a TUI before Enter.
var enterPause = 120 * time.Millisecond

// SendKeys presses named keys (Enter, Escape, Up, C-c, ...) or single
// printable characters in order. Named keys and literal characters go in
// separate send-keys calls because -l applies to everything after it.
func (c *Client) SendKeys(ctx context.Context, paneID string, keys []string) error {
	cmds, err := keyCommands(paneID, keys)
	if err != nil {
		return err
	}
	for _, args := range cmds {
		if _, err := c.run(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// keyCommands validates keys and groups them into send-keys argv lists: a
// run of named keys shares one call, a run of literal characters shares one
// -l call.
func keyCommands(paneID string, keys []string) ([][]string, error) {
	if !ValidPaneID(paneID) {
		return nil, errors.New("tmux: invalid pane id")
	}
	if err := term.CheckKeys(keys); err != nil {
		return nil, fmt.Errorf("tmux: %w", err)
	}
	var cmds [][]string
	var cur []string
	literal := false
	flush := func() {
		if len(cur) > 0 {
			cmds = append(cmds, cur)
			cur = nil
		}
	}
	for _, k := range keys {
		switch {
		case term.NamedKey(k):
			if literal {
				flush()
			}
			literal = false
			if cur == nil {
				cur = []string{"send-keys", "-t", paneID}
			}
			cur = append(cur, k)
		default:
			if !literal {
				flush()
			}
			literal = true
			if cur == nil {
				cur = []string{"send-keys", "-t", paneID, "-l", "--"}
			}
			cur = append(cur, k)
		}
	}
	flush()
	return cmds, nil
}

// Capture returns the visible screen plus up to scrollback lines of history.
func (c *Client) Capture(ctx context.Context, paneID string, scrollback int) (*term.Screen, error) {
	if !ValidPaneID(paneID) {
		return nil, errors.New("tmux: invalid pane id")
	}
	if scrollback < 0 || scrollback > 5000 {
		scrollback = 200
	}
	out, err := c.run(ctx, "capture-pane", "-p", "-e", "-t", paneID, "-S", "-"+strconv.Itoa(scrollback))
	if err != nil {
		return nil, err
	}
	meta, err := c.run(ctx, "display-message", "-p", "-t", paneID, "#{cursor_x}\t#{cursor_y}\t#{pane_width}\t#{pane_height}\t#{pane_in_mode}")
	if err != nil {
		return nil, err
	}
	s := &term.Screen{Lines: strings.Split(strings.TrimRight(out, "\n"), "\n")}
	f := strings.Split(strings.TrimSpace(meta), "\t")
	if len(f) >= 5 {
		s.CursorX, _ = strconv.Atoi(f[0])
		s.CursorY, _ = strconv.Atoi(f[1])
		s.Width, _ = strconv.Atoi(f[2])
		s.Height, _ = strconv.Atoi(f[3])
		s.InMode = f[4] == "1"
	}
	return s, nil
}

// NewSession starts a detached tmux session running argv in dir and returns
// the pane id. argv[0] is resolved via PATH by tmux's default shell-less
// exec. tab names the session's one window; empty leaves the name to tmux.
func (c *Client) NewSession(ctx context.Context, name, tab, dir string, argv []string) (string, error) {
	if tab != "" && !sessionNameRe.MatchString(tab) {
		return "", errors.New("tmux: invalid window name")
	}
	return c.newSession(ctx, name, tab, dir, argv, nil)
}

func (c *Client) newSession(ctx context.Context, name, window, dir string, argv []string, env map[string]string) (string, error) {
	if !sessionNameRe.MatchString(name) {
		return "", errors.New("tmux: invalid session name")
	}
	if len(argv) == 0 {
		return "", errors.New("tmux: empty command")
	}
	args := []string{"new-session", "-d", "-P", "-F", "#{pane_id}", "-s", name, "-c", dir, "-x", "220", "-y", "60"}
	if window != "" {
		args = append(args, "-n", window)
	}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, "--")
	args = append(args, argv...)
	var out string
	var err error
	if w := spawnWrapper(c.serverRunning(ctx), haveSystemdRun(), inSystemdService(), time.Now().UnixNano()); w != nil {
		// The first session starts the tmux server; a transient scope keeps
		// it (and every agent it hosts) out of the daemon's cgroup, so a
		// service restart does not kill the sessions.
		out, err = c.runWith(ctx, w, args...)
	} else {
		out, err = c.run(ctx, args...)
	}
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(out)
	if !ValidPaneID(id) {
		return "", fmt.Errorf("tmux: unexpected pane id %q", id)
	}
	// Keep the window open after the program exits so the user can read the end.
	_, _ = c.run(ctx, "set-option", "-t", name, "remain-on-exit", "on")
	return id, nil
}

// NewTab opens a detached window named name in the existing session,
// running argv in dir, and returns its pane id. The window stays open after
// the program exits so its last screen can still be read.
func (c *Client) NewTab(ctx context.Context, session, name, dir string, argv []string) (string, error) {
	if !sessionNameRe.MatchString(session) {
		return "", errors.New("tmux: invalid session name")
	}
	if !sessionNameRe.MatchString(name) {
		return "", errors.New("tmux: invalid window name")
	}
	if len(argv) == 0 {
		return "", errors.New("tmux: empty command")
	}
	// "=name:" targets the session by exact name and lets tmux pick the
	// next free window index.
	args := []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=" + session + ":", "-n", name, "-c", dir, "--"}
	args = append(args, argv...)
	out, err := c.run(ctx, args...)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(out)
	if !ValidPaneID(id) {
		return "", fmt.Errorf("tmux: unexpected pane id %q", id)
	}
	_, _ = c.run(ctx, "set-option", "-w", "-t", id, "remain-on-exit", "on")
	return id, nil
}

// Close closes the pane, the window that holds it, or its whole session.
// The session is named by its id, read from the pane, so a session of a
// similar name is never the one closed.
func (c *Client) Close(ctx context.Context, paneID string, scope term.Scope) error {
	if !ValidPaneID(paneID) {
		return errors.New("tmux: invalid pane id")
	}
	var err error
	switch scope {
	case term.ScopePane:
		_, err = c.run(ctx, "kill-pane", "-t", paneID)
	case term.ScopeTab:
		_, err = c.run(ctx, "kill-window", "-t", paneID)
	case term.ScopeSession:
		var out string
		if out, err = c.run(ctx, "display-message", "-p", "-t", paneID, "#{session_id}"); err != nil {
			break
		}
		id := strings.TrimSpace(out)
		if !sessionIDRe.MatchString(id) {
			return fmt.Errorf("tmux: unexpected session id %q", id)
		}
		_, err = c.run(ctx, "kill-session", "-t", id)
	default:
		return errors.New("tmux: unknown scope")
	}
	if err != nil && isNotFound(err) {
		return term.ErrNotFound
	}
	return err
}

var sessionIDRe = regexp.MustCompile(`^\$[0-9]{1,8}$`)

// isNotFound reports whether tmux said the pane, window or session is gone.
func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	m := err.Error()
	return strings.Contains(m, "can't find") || isNoServer(err)
}

// NewPrivateClient returns a client bound to its own tmux server socket
// (tmux -L name), separate from the user's default server. Tests use it.
func NewPrivateClient(binary, socket string) *Client {
	return &Client{Binary: binary, extraArgs: []string{"-L", socket}}
}

// serverRunning reports whether a tmux server answers.
func (c *Client) serverRunning(ctx context.Context) bool {
	_, err := c.run(ctx, "list-sessions")
	return err == nil || !isNoServer(err)
}

func isNoServer(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "error connecting"))
}

func haveSystemdRun() bool {
	_, err := exec.LookPath("systemd-run")
	return err == nil
}

// inSystemdService is true when the daemon runs as a systemd unit.
func inSystemdService() bool { return os.Getenv("INVOCATION_ID") != "" }

// spawnWrapper returns the command prefix that starts the tmux server in its
// own transient scope, or nil when the server already runs, systemd-run is
// missing, or the daemon is not a systemd service.
func spawnWrapper(serverRunning, haveSystemdRun, inService bool, now int64) []string {
	if serverRunning || !haveSystemdRun || !inService {
		return nil
	}
	return []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit", fmt.Sprintf("porthole-tmux-%d", now), "--"}
}

// runWith runs tmux through a wrapper command (the wrapper gets the tmux
// binary and its arguments appended).
func (c *Client) runWith(ctx context.Context, wrapper []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	full := append(append(append([]string{}, wrapper[1:]...), c.bin()), c.extraArgs...)
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, wrapper[0], full...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("tmux %s: %s", args[0], msg)
	}
	return out.String(), nil
}

// CloseSession kills the session of that exact name.
func (c *Client) CloseSession(ctx context.Context, name string) error {
	if !sessionNameRe.MatchString(name) {
		return errors.New("tmux: invalid session name")
	}
	_, err := c.run(ctx, "kill-session", "-t", "="+name)
	return err
}

// HasSession reports whether a session with this exact name exists.
func (c *Client) HasSession(ctx context.Context, name string) bool {
	if !sessionNameRe.MatchString(name) {
		return false
	}
	_, err := c.run(ctx, "has-session", "-t", "="+name)
	return err == nil
}

// Attached reports whether a terminal is attached to the tmux session, so a
// person at the keyboard could answer a prompt there. Unknown counts as
// attached, which keeps the daemon from stalling a terminal it cannot see.
func (c *Client) Attached(ctx context.Context, name string) bool {
	if !sessionNameRe.MatchString(name) {
		return true
	}
	out, err := c.run(ctx, "display-message", "-p", "-t", "="+name, "#{session_attached}")
	if err != nil {
		return true
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	return err != nil || n > 0
}

// Resize sets the pane's window size so the TUI matches the phone layout.
func (c *Client) Resize(ctx context.Context, paneID string, cols, rows int) error {
	if !ValidPaneID(paneID) {
		return errors.New("tmux: invalid pane id")
	}
	if err := term.CheckSize(cols, rows); err != nil {
		return fmt.Errorf("tmux: %w", err)
	}
	_, err := c.run(ctx, "resize-window", "-t", paneID, "-x", strconv.Itoa(cols), "-y", strconv.Itoa(rows))
	return err
}
