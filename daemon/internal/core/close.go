package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// Closing ends programs, so every close first lists the terminals again and
// checks that what it is about to close is still what the caller saw: pane
// ids are reused once a tmux server restarts, and a pane can change hands
// between a list and the tap that follows it.

const (
	// closeGrace is how long a closed pane's agent has to end on the
	// terminal's hang-up before it is asked to (SIGTERM), and closeKill how
	// long after that before it is made to (SIGKILL).
	closeGrace = 2 * time.Second
	closeKill  = 3 * time.Second
	// deadCloseAfter is how long a pane the daemon started is kept after
	// its program ended, so its last screen can still be read at the
	// machine. It is the time a finished run's window is kept.
	deadCloseAfter = runKillAfterEnd
)

// ErrTerminalChanged is returned when what a close names is no longer what
// the caller listed.
var ErrTerminalChanged = errors.New("the terminal changed since it was listed; refresh and try again")

// TermSession is one session of a terminal with its tabs and panes.
type TermSession struct {
	Terminal string `json:"terminal"`
	Name     string `json:"name"`
	ID       string `json:"id"`
	// Attached counts the people looking at the session at the machine.
	Attached int `json:"attached"`
	// StartedHere is set for a session the daemon started for an agent.
	StartedHere bool      `json:"started_here,omitempty"`
	Tabs        []TermTab `json:"tabs"`
}

// TermTab is one tab (a tmux window) of a session.
type TermTab struct {
	ID    string     `json:"id"`
	Name  string     `json:"name,omitempty"`
	Index int        `json:"index"`
	Panes []TermPane `json:"panes"`
}

// TermPane is one pane. Token names it for terminal.close: it changes when
// the pane is no longer the one listed.
type TermPane struct {
	PaneID  string `json:"pane_id"`
	Token   string `json:"token"`
	PID     int    `json:"pid,omitempty"`
	Program string `json:"program,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Title   string `json:"title,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	// Dead is set when the pane's program ended and the pane was kept.
	Dead bool `json:"dead,omitempty"`
	// Kind says what the daemon knows the pane for: "agent" (SessionKey is
	// its session), "run" (RunID of SessionKey), "usage" (the daemon's own
	// read of an account's usage, which cannot be closed) or "".
	Kind       string `json:"kind,omitempty"`
	SessionKey string `json:"session_key,omitempty"`
	RunID      string `json:"run_id,omitempty"`
}

// paneToken names a pane as it was listed.
func paneToken(p term.Pane) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%d", p.Backend, p.PaneID, p.SessionID, p.SessionName, p.TabID, p.PID)))
	return hex.EncodeToString(h[:8])
}

// cleanText makes text a program in a pane chose fit to show: no control or
// invisible formatting characters, and at most max runes.
func cleanText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max {
			b.WriteRune('…')
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// isUsagePane and isRunPane report whether a pane is one the daemon opened
// for its own read of an account's usage, or for a run. A session of its
// own carries the name on the session, a tab in someone's session on the tab.
func isUsagePane(p term.Pane) bool {
	return strings.HasPrefix(p.WindowName, usageWindowPrefix) || strings.HasPrefix(p.SessionName, usageWindowPrefix)
}

func isRunPane(p term.Pane) bool {
	return strings.HasPrefix(p.WindowName, runWindowPrefix) || strings.HasPrefix(p.SessionName, runWindowPrefix)
}

// startedHere reports whether a session name is one Spawn gives: the
// prefix, a provider and eight hex digits.
func (r *Registry) startedHere(name string) bool {
	r.spawnNameOnce.Do(func() {
		var names []string
		for _, p := range r.provs {
			names = append(names, regexp.QuoteMeta(p.Name()))
		}
		r.spawnNameRe = regexp.MustCompile("^" + regexp.QuoteMeta(r.sessionPrefix()) + "-(" + strings.Join(names, "|") + ")-[0-9a-f]{8}$")
	})
	return len(r.provs) > 0 && r.spawnNameRe.MatchString(name)
}

// sessionPrefix starts the name of every session the daemon starts.
func (r *Registry) sessionPrefix() string { return firstNonEmpty(r.cfg.Tmux.SessionPrefix, "ph") }

// inScope returns the panes a close of target at scope takes.
func inScope(panes []term.Pane, target term.Pane, scope term.Scope) []term.Pane {
	var out []term.Pane
	for _, p := range panes {
		if p.Backend != target.Backend || p.SessionID != target.SessionID {
			continue
		}
		switch scope {
		case term.ScopePane:
			if p.PaneID != target.PaneID {
				continue
			}
		case term.ScopeTab:
			if p.TabID != target.TabID {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

// paneRefs maps each pane the registry knows something about to what it is
// known for: a running session, or a run.
func (r *Registry) paneRefs() map[string]TermPane {
	refs := map[string]TermPane{}
	r.runsMu.Lock()
	for key, m := range r.runs {
		for id, st := range m {
			if st.run.PaneID != "" {
				refs[st.run.PaneID] = TermPane{Kind: "run", SessionKey: key, RunID: id}
			}
		}
	}
	r.runsMu.Unlock()
	r.mu.RLock()
	for key, s := range r.sessions {
		if s.Running && s.PaneID != "" {
			refs[s.PaneID] = TermPane{Kind: "agent", SessionKey: key}
		}
	}
	r.mu.RUnlock()
	return refs
}

// Terminals lists every session of every terminal with its tabs and panes,
// whether or not an agent runs in it.
func (r *Registry) Terminals(ctx context.Context) ([]TermSession, error) {
	panes, err := r.tm.ListPanes(ctx)
	if err != nil && len(panes) == 0 {
		return nil, err
	}
	refs := r.paneRefs()
	type sk struct{ backend, id string }
	sessions := map[sk]*TermSession{}
	tabs := map[sk]map[string]*TermTab{}
	var order []sk
	for _, p := range panes {
		k := sk{p.Backend, p.SessionID}
		s := sessions[k]
		if s == nil {
			s = &TermSession{Terminal: p.Backend, Name: cleanText(p.SessionName, 64), ID: p.SessionID, StartedHere: r.startedHere(p.SessionName)}
			sessions[k], tabs[k] = s, map[string]*TermTab{}
			order = append(order, k)
		}
		if p.Attached > s.Attached {
			s.Attached = p.Attached
		}
		t := tabs[k][p.TabID]
		if t == nil {
			t = &TermTab{ID: p.TabID, Name: cleanText(p.WindowName, 64), Index: p.WindowIndex}
			tabs[k][p.TabID] = t
		}
		tp := TermPane{PaneID: p.PaneID, Token: paneToken(p), PID: p.PID, Program: cleanText(p.Command, 64), Cwd: cleanText(p.Path, 256), Title: cleanText(p.Title, 128), Width: p.Width, Height: p.Height, Dead: p.Dead}
		if ref, ok := refs[p.PaneID]; ok {
			tp.Kind, tp.SessionKey, tp.RunID = ref.Kind, ref.SessionKey, ref.RunID
		}
		switch {
		case isUsagePane(p):
			tp.Kind, tp.SessionKey, tp.RunID = "usage", "", ""
		case tp.Kind == "" && isRunPane(p):
			tp.Kind = "run"
		}
		t.Panes = append(t.Panes, tp)
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].backend != order[j].backend {
			return order[i].backend < order[j].backend
		}
		return sessions[order[i]].Name < sessions[order[j]].Name
	})
	out := make([]TermSession, 0, len(order))
	for _, k := range order {
		s := sessions[k]
		for _, t := range tabs[k] {
			s.Tabs = append(s.Tabs, *t)
		}
		sort.SliceStable(s.Tabs, func(i, j int) bool {
			if s.Tabs[i].Index != s.Tabs[j].Index {
				return s.Tabs[i].Index < s.Tabs[j].Index
			}
			return s.Tabs[i].ID < s.Tabs[j].ID
		})
		out = append(out, *s)
	}
	return out, nil
}

// CloseSession closes the pane an agent session runs in, the tab that
// holds it, or its whole terminal session.
func (r *Registry) CloseSession(ctx context.Context, key string, scope term.Scope) error {
	if !term.ValidScope(scope) {
		return errors.New("scope must be pane, tab or session")
	}
	s, ok := r.Get(key)
	if !ok {
		return errors.New("unknown session")
	}
	if !s.Running || !s.Controllable || s.PaneID == "" {
		return errors.New("session has no pane to close")
	}
	panes, err := r.tm.ListPanes(ctx)
	if err != nil && len(panes) == 0 {
		return err
	}
	target, ok := findPane(panes, s.PaneID)
	if !ok {
		r.Kick()
		return errors.New("the session's pane is already gone")
	}
	// The pane must still hold this session's agent.
	if s.PID > 0 {
		procs, err := proc.Processes(ctx)
		if err != nil {
			return errors.New("could not check what the pane runs")
		}
		if !paneHolds(procs, target, s.PID) {
			r.Kick()
			return ErrTerminalChanged
		}
	} else if target.SessionName != s.TmuxSession {
		// A session still starting has no process yet; its pane is known by
		// the session the daemon made for it.
		r.Kick()
		return ErrTerminalChanged
	}
	r.log.Info("close", "session", key, "scope", scope, "terminal", target.Backend, "pane", target.PaneID)
	return r.closePanes(ctx, panes, target, scope)
}

// CloseTerminal closes a pane listed by Terminals, its tab or its session.
// token is the pane's Token from that list.
func (r *Registry) CloseTerminal(ctx context.Context, paneID, token string, scope term.Scope) error {
	if !term.ValidScope(scope) {
		return errors.New("scope must be pane, tab or session")
	}
	if !term.ValidPaneID(paneID) {
		return errors.New("bad pane id")
	}
	panes, err := r.tm.ListPanes(ctx)
	if err != nil && len(panes) == 0 {
		return err
	}
	target, ok := findPane(panes, paneID)
	if !ok || token == "" || paneToken(target) != token {
		return ErrTerminalChanged
	}
	r.log.Info("close", "terminal", target.Backend, "terminal_session", target.SessionName, "pane", paneID, "scope", scope)
	// A run's window goes the way a dismissed run's does, so the run is
	// forgotten with it.
	if scope != term.ScopeSession && !isUsagePane(target) {
		if ref, ok := r.paneRefs()[paneID]; ok && ref.Kind == "run" {
			defer r.Kick()
			return r.DismissRun(ctx, ref.SessionKey, ref.RunID)
		}
	}
	return r.closePanes(ctx, panes, target, scope)
}

// closePanes closes target at scope and sees to it that the agents that ran
// in what closed have ended.
func (r *Registry) closePanes(ctx context.Context, panes []term.Pane, target term.Pane, scope term.Scope) error {
	gone := inScope(panes, target, scope)
	closing := map[string]bool{}
	for _, p := range gone {
		if isUsagePane(p) {
			return errors.New("Porthole is reading an account's usage there; it closes by itself")
		}
		closing[p.PaneID] = true
	}
	type agent struct {
		pid int
		id  string
	}
	var agents []agent
	r.mu.RLock()
	for _, s := range r.sessions {
		if s.Running && s.PID > 0 && closing[s.PaneID] {
			if id := proc.Identity(s.PID); id != "" {
				agents = append(agents, agent{s.PID, id})
			}
		}
	}
	r.mu.RUnlock()
	if err := r.tm.Close(ctx, target.PaneID, scope); err != nil {
		r.Kick()
		if errors.Is(err, term.ErrNotFound) {
			return errors.New("it is already gone")
		}
		return err
	}
	r.mu.Lock()
	for id := range closing {
		delete(r.deadSince, id)
	}
	r.mu.Unlock()
	r.Kick()
	if len(agents) > 0 {
		go func() {
			// The terminal hung the agents up when it closed. One that is
			// still there has no terminal any more: ask it to end, then end it.
			time.Sleep(r.closeGraceOr(closeGrace))
			left := agents[:0]
			for _, a := range agents {
				if proc.Identity(a.pid) == a.id {
					r.log.Info("agent outlived its pane: SIGTERM", "pid", a.pid)
					_ = syscall.Kill(a.pid, syscall.SIGTERM)
					left = append(left, a)
				}
			}
			if len(left) > 0 {
				time.Sleep(r.closeGraceOr(closeKill))
				for _, a := range left {
					if proc.Identity(a.pid) == a.id {
						r.log.Warn("agent ignored SIGTERM: SIGKILL", "pid", a.pid)
						_ = syscall.Kill(a.pid, syscall.SIGKILL)
					}
				}
			}
			r.Kick()
		}()
	}
	return nil
}

func (r *Registry) closeGraceOr(d time.Duration) time.Duration {
	if r.closeGrace > 0 {
		return r.closeGrace
	}
	return d
}

func findPane(panes []term.Pane, id string) (term.Pane, bool) {
	for _, p := range panes {
		if p.PaneID == id {
			return p, true
		}
	}
	return term.Pane{}, false
}

// paneHolds reports whether pid is the pane's own program or runs below it.
func paneHolds(procs map[int]proc.Process, p term.Pane, pid int) bool {
	if p.Dead || p.PID <= 0 {
		return false
	}
	if p.PID == pid {
		return true
	}
	for _, d := range proc.Descendants(procs, p.PID) {
		if d.PID == pid {
			return true
		}
	}
	return false
}

// reapDead closes the panes of sessions the daemon started once their
// program has been ended for deadCloseAfter. A pane found dead when the
// daemon starts is counted from then. Nothing the daemon did not start is
// ever closed here.
func (r *Registry) reapDead(ctx context.Context, panes []term.Pane) {
	after := r.deadAfter
	if after <= 0 {
		after = deadCloseAfter
	}
	now := time.Now()
	var due []term.Pane
	r.mu.Lock()
	seen := map[string]bool{}
	for _, p := range panes {
		if !p.Dead || !r.startedHere(p.SessionName) || isRunPane(p) || isUsagePane(p) {
			continue
		}
		seen[p.PaneID] = true
		since, ok := r.deadSince[p.PaneID]
		if !ok {
			r.deadSince[p.PaneID] = now
			continue
		}
		if now.Sub(since) >= after {
			due = append(due, p)
		}
	}
	for id := range r.deadSince {
		if !seen[id] {
			delete(r.deadSince, id)
		}
	}
	r.mu.Unlock()
	for _, p := range due {
		r.log.Info("closing a pane whose agent ended", "terminal", p.Backend, "terminal_session", p.SessionName, "pane", p.PaneID)
		if err := r.tm.Close(ctx, p.PaneID, term.ScopePane); err != nil && !errors.Is(err, term.ErrNotFound) {
			r.log.Warn("pane not closed", "pane", p.PaneID, "err", err)
			continue
		}
		r.mu.Lock()
		delete(r.deadSince, p.PaneID)
		r.mu.Unlock()
	}
}

// Kick asks for a scan now instead of at the next tick.
func (r *Registry) Kick() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}
