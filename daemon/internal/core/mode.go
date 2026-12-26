package core

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Permission modes as Claude Code names them in hook payloads and on the
// --permission-mode flag.
const (
	ModeDefault     = "default"
	ModeAcceptEdits = "acceptEdits"
	ModePlan        = "plan"
	ModeAuto        = "auto"
	ModeDontAsk     = "dontAsk"
	ModeBypass      = "bypassPermissions"
)

// modeCycle is the order Shift+Tab walks. bypassPermissions and auto are only
// in the cycle when the session has them; dontAsk never is. The CLI goes from
// the last available mode back to default.
var modeCycle = []string{ModeDefault, ModeAcceptEdits, ModePlan, ModeBypass, ModeAuto}

// modeLabels maps the status-bar text the CLI prints under the input box to
// the mode name. The bar reads e.g. "⏸ plan mode on (shift+tab to cycle)".
var modeLabels = []struct{ text, mode string }{
	{"manual mode on", ModeDefault},
	{"accept edits on", ModeAcceptEdits},
	{"plan mode on", ModePlan},
	{"auto mode on", ModeAuto},
	{"don't ask on", ModeDontAsk},
	{"bypass permissions on", ModeBypass},
}

// ValidMode reports whether m is a mode name the CLI accepts.
func ValidMode(m string) bool {
	switch m {
	case ModeDefault, ModeAcceptEdits, ModePlan, ModeAuto, ModeDontAsk, ModeBypass:
		return true
	}
	return false
}

// parseShells finds the number of background shell commands in the status
// bar under the input box, which reads e.g. "⏵⏵ auto mode on · 2 shells ·
// ↓ to manage". Only the lines under the box are read, and only a part that
// is the count and nothing else: the conversation above says "2 shells still
// running" long after they ended, and a subagent row under the bar says
// "waiting on 2 shells". It returns 0 when no count is shown.
func parseShells(raw []string) int {
	for i := len(raw) - 1; i >= 0; i-- {
		l := strings.TrimSpace(strings.ReplaceAll(stripANSI(raw[i]), " ", " "))
		if strings.HasPrefix(l, "─") {
			return 0 // the input box: the bar is below it
		}
		for _, part := range strings.Split(l, "·") {
			f := strings.Fields(part)
			if len(f) != 2 || (f[1] != "shell" && f[1] != "shells") {
				continue
			}
			if n, err := strconv.Atoi(f[0]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// parseModeLine finds the permission-mode status bar in captured pane lines
// (ANSI may be present) and returns the mode it names. The bar is hidden
// while a dialog is open, so ok=false does not mean the mode changed.
func parseModeLine(raw []string) (mode string, ok bool) {
	for i := len(raw) - 1; i >= 0; i-- {
		l := strings.ToLower(strings.ReplaceAll(stripANSI(raw[i]), " ", " "))
		if !strings.Contains(l, "⏸") && !strings.Contains(l, "⏵⏵") {
			continue
		}
		for _, m := range modeLabels {
			if strings.Contains(l, m.text) {
				return m.mode, true
			}
		}
	}
	return "", false
}

// modeKnown reports whether mode is one a session of the provider can be in:
// a Claude Code mode, or one the provider lists.
func (r *Registry) modeKnown(prov, mode string) bool {
	// A provider that reads its own screen names its own modes; the Claude
	// Code names are for the screen drivers in this package.
	if _, own := r.screenReader(prov); !own && !r.isRemote(prov) && ValidMode(mode) {
		return true
	}
	for _, m := range r.caps(prov).Modes {
		if m == mode {
			return true
		}
	}
	return false
}

// modeOn reads the permission mode a pane shows, with the provider's own
// screen reader when it has one.
func (r *Registry) modeOn(prov string, lines []string) (string, bool) {
	if sr, ok := r.screenReader(prov); ok {
		m := sr.ReadScreen(plainLines(lines)).Mode
		return m, m != ""
	}
	return parseModeLine(lines)
}

// SetPermissionMode records the mode a hook or the screen reported.
func (r *Registry) SetPermissionMode(key, mode string) {
	s, ok := r.Get(key)
	if !ok || s.PermissionMode == mode || !r.modeKnown(s.Provider, mode) {
		return
	}
	s.PermissionMode = mode
	r.upsert(s)
}

// modeStep is one Shift+Tab press followed by a read of the status bar; it
// returns the mode shown, or "" when the bar is not visible.
type modeStep func() (string, error)

// walkMode presses step until the bar shows target, giving up after limit
// presses. It returns the mode reached, so the caller can say how far the
// cycle got when the target is not in it.
func walkMode(target string, step modeStep, limit int) (string, error) {
	last := ""
	for i := 0; i < limit; i++ {
		got, err := step()
		if err != nil {
			return last, err
		}
		if got != "" {
			last = got
		}
		if got == target {
			return got, nil
		}
	}
	return last, fmt.Errorf("mode %s is not in this session's cycle (stopped at %s)", target, firstNonEmpty(last, "unknown"))
}

// SetMode switches a controllable session to target by pressing Shift+Tab
// until the status bar names it. It refuses while a dialog is open, since
// Tab means something else there.
func (r *Registry) SetMode(ctx context.Context, key, target string) (string, error) {
	s, ok := r.Get(key)
	if !ok {
		// Kept for callers that tell an unknown mode from an unknown session.
		if !ValidMode(target) {
			return "", errors.New("unknown permission mode")
		}
		return "", errors.New("session is not controllable")
	}
	if reached, handled, err := r.setModeRemote(ctx, s, target); handled {
		return reached, err
	}
	if r.isRemote(s.Provider) {
		// Its mode is set through its own service only: Shift+Tab and the
		// status bar read below are another CLI's.
		return "", errors.New("the session is not running, so its mode cannot be changed")
	}
	if !r.modeKnown(s.Provider, target) {
		return "", errors.New("unknown permission mode")
	}
	if target == ModeDontAsk {
		return "", errors.New("don't-ask mode can only be set when the session starts")
	}
	if !s.Controllable {
		return "", errors.New("session is not controllable")
	}
	if !r.caps(s.Provider).ModeSwitch {
		return "", errors.New("this session's mode cannot be changed while it runs")
	}
	// One more press than the longest cycle the CLI could have.
	limit := len(modeCycle) + 1
	if n := len(r.caps(s.Provider).Modes) + 1; n > limit {
		limit = n
	}
	if s.Question != nil || s.Status == transcript.StatusWaitingPermission || r.perm.HasPending(key) {
		return "", errors.New("answer the open dialog first")
	}
	r.mu.Lock()
	if r.answering[key] {
		r.mu.Unlock()
		return "", errors.New("session is busy answering a dialog")
	}
	r.answering[key] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.answering, key)
		r.mu.Unlock()
	}()
	read := func() (string, error) {
		scr, err := r.tm.Capture(ctx, s.PaneID, 0)
		if err != nil {
			return "", err
		}
		m, _ := r.modeOn(s.Provider, scr.Lines)
		return m, nil
	}
	start, err := read()
	if err != nil {
		return "", err
	}
	if start == "" {
		return "", errors.New("the mode bar is not visible; is a dialog open?")
	}
	if start == target {
		r.SetPermissionMode(key, start)
		return start, nil
	}
	step := func() (string, error) {
		if err := r.tm.SendKeys(ctx, s.PaneID, []string{"BTab"}); err != nil {
			return "", err
		}
		time.Sleep(modeSettle)
		return read()
	}
	got, err := walkMode(target, step, limit)
	if err != nil && got != "" && got != start {
		// The target is not in this session's cycle: go back to where the
		// session was rather than leave it in whatever mode the walk ended on.
		if back, berr := walkMode(start, step, limit); berr == nil {
			got = back
		}
	}
	if got != "" {
		r.SetPermissionMode(key, got)
	}
	if err != nil {
		return got, err
	}
	r.log.Info("mode set", "session", key, "mode", got)
	return got, nil
}

// modeSettle is how long the CLI takes to redraw the bar after Shift+Tab.
var modeSettle = 150 * time.Millisecond
