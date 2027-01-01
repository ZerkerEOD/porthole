package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// A permission prompt the CLI draws in the terminal, once the PermissionRequest
// hook returned without a decision (nobody was watching, or the hook timed
// out). Stripped of ANSI it looks like:
//
//	────────────────────────────────
//	 Bash command                        header: the kind of action
//	 Tip: auto mode handles these …      skipped
//	 Create empty probe1.txt …           description
//	╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
//	 │ touch …/probe1.txt                detail: the command, file content or plan
//	╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
//	 Do you want to proceed?             prompt
//	 ❯ 1. Yes
//	   2. Yes, and always allow access to …
//	      from this project               wrapped option text
//	   3. Yes, and switch to auto mode · auto mode handles …
//	   4. No
//	 Esc to cancel · Tab to amend         footer
//
// File edits say "Create file" / "Do you want to create x?" with the content
// as detail. The plan approval dialog ("Ready to code?") keeps the plan in a
// scrolling box and ends with "ctrl+g to edit in Vim · <plan file>".
//
// Claude Code 2.1.358 draws the same dialog with its key hints in lower case
// and in another order, and says why it asks when a rule made it ask:
//
//	╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
//	 touch …/probe2.txt                  detail, without the bar
//	╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
//
//	 Rule Bash(touch:*) from … overrides auto mode.     reason
//	 /permissions to let auto mode decide                skipped
//
//	 Do you want to proceed?
//	 ❯ 1. Yes
//	   2. No
//
//	 tab to amend · ctrl+x r to report unwanted prompt · esc to cancel
//
// Its plan dialog ends "ctrl+g to edit in Vim · <plan file> · esc to cancel".
type permDialog struct {
	Tool        string   // header text: "Bash command", "Create file", "Plan approval"
	Description string   // lines between header and detail
	Detail      string   // command, content or plan text
	Prompt      string   // the question line above the options
	Options     []string // as numbered on screen
	// partial is set when Detail is only the start of a plan: the plan is
	// longer than its box, whose lower rule is then not on screen.
	partial bool
}

var (
	permOptionRe = regexp.MustCompile(`^\s*(?:❯\s*)?(\d+)\.\s+(.*\S)\s*$`)
	fullRuleRe   = regexp.MustCompile(`^\s*(?:─{8,}|▔{8,})\s*$`)
	detailRuleRe = regexp.MustCompile(`^\s*╌{8,}\s*$`)
	// Hints the CLI appends to an option, not part of its meaning.
	optionHintRe = regexp.MustCompile(`\s*·\s*auto mode handles these prompts for you$|\s*shift\+tab to approve with this feedback$`)
)

// maxWhyLines bounds the reason read between a dialog's detail and its
// question.
const maxWhyLines = 4

// planHint is the key hint only the plan dialog's footer carries.
const planHint = "ctrl+g to edit in vim"

// hints splits a footer line into its key hints, lower-cased: the CLI joins
// them with " · ", and has changed their case and their order.
func hints(l string) []string {
	parts := strings.Split(l, "·")
	for i, p := range parts {
		parts[i] = strings.ToLower(strings.TrimSpace(p))
	}
	return parts
}

// planFile returns the plan file the dialog footer names, or "". The file
// is a hint of its own in that footer, last or followed by "esc to cancel".
func planFile(raw []string) string {
	for i := len(raw) - 1; i >= 0; i-- {
		l := strings.TrimSpace(strings.ReplaceAll(stripANSI(raw[i]), "\u00a0", " "))
		if l == "" || !permFooter(l) {
			continue
		}
		if !strings.Contains(strings.ToLower(l), planHint) {
			return ""
		}
		for _, p := range strings.Split(l, "·") {
			if p = strings.TrimSpace(p); strings.HasSuffix(p, ".md") && !strings.ContainsAny(p, " \t") {
				return p
			}
		}
		return ""
	}
	return ""
}

// maxPlanBytes bounds what is read from a plan file into a request.
const maxPlanBytes = 64 << 10

// readPlan returns the plan text when path (as the CLI prints it) resolves
// inside one of the allowed plans directories. The CLI writes "~" for home,
// and a path relative to the session's folder cwd when the file is under
// it: a session started in the home folder shows ".claude/plans/x.md".
// Anything that resolves elsewhere is left unread: the path came off a
// terminal screen.
func readPlan(path, cwd string, allowedDirs []string) (string, error) {
	if path == "" {
		return "", errors.New("no plan file on screen")
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		if cwd == "" || !filepath.IsAbs(cwd) {
			return "", fmt.Errorf("%s is relative and the session's folder is not known", path)
		}
		path = filepath.Join(cwd, path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	ok := false
	for _, d := range allowedDirs {
		dr, err := filepath.EvalSymlinks(d)
		if err != nil {
			continue
		}
		if strings.HasPrefix(real, dr+string(filepath.Separator)) {
			ok = true
			break
		}
	}
	if !ok {
		return "", fmt.Errorf("%s is outside the plans directories %v", real, allowedDirs)
	}
	// A plan is a file. A pipe or a device under that name would hold the
	// scan at its open or its read for as long as nothing writes to it.
	if st, err := os.Stat(real); err != nil {
		return "", err
	} else if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", real)
	}
	f, err := os.Open(real)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPlanBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxPlanBytes {
		b = append(b[:maxPlanBytes], []byte("\n\n[plan truncated]")...)
	}
	return strings.TrimSpace(string(b)), nil
}

// plansDirs lists where the session's CLI keeps plan files.
func (r *Registry) plansDirs(s Session) []string {
	var out []string
	add := func(dir string) {
		for _, have := range out {
			if have == dir {
				return
			}
		}
		out = append(out, dir)
	}
	// The home the process itself runs from comes first: started through an
	// account switcher it is not the profile the session is listed under.
	if p, ok := r.Provider(s.Provider); ok && s.PID > 0 {
		if pk, ok := p.(provider.PlanKeeper); ok {
			if dir := pk.PlansDir(s.PID); dir != "" && filepath.IsAbs(dir) {
				add(filepath.Clean(dir))
			}
		}
	}
	if s.Profile != "" {
		add(filepath.Join(s.Profile, "plans"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(home, ".claude", "plans"))
	}
	return out
}

// The check the CLI makes before it starts in a folder it has not been told
// to trust. In the home folder it makes it at every start.
const (
	trustTitle = "Trust this folder?"
	trustTool  = "Trust this folder"
)

var (
	trustOptionRe = regexp.MustCompile(`^\s*(❯\s*)?(\S.*\S)\s*$`)
	learnMoreRe   = regexp.MustCompile(`\s*Learn more\b.*$`)
)

// parseTrustDialog reads the folder trust check: its title, the folder,
// what the CLI says about trusting it, and its two choices, which carry no
// numbers and of which the first, "No, exit", is the one selected. Nothing
// has started while it is up: a session started from the app stays
// "starting" until it is answered, so it is put to the person like any
// other prompt. It is read only with the pointer on the first choice, which
// is where the keys that answer it count from.
func parseTrustDialog(lines []string) (d permDialog, ok bool) {
	footer := -1
	for i := len(lines) - 1; i >= 0; i-- {
		hs := hints(lines[i])
		if slices.Contains(hs, "enter to confirm") && slices.Contains(hs, "esc to cancel") {
			footer = i
			break
		}
	}
	title := -1
	for i := footer - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == trustTitle {
			title = i
			break
		}
	}
	if footer < 0 || title < 0 {
		return d, false
	}
	// The choices are the last block of lines above the hints.
	end := footer - 1
	for end > title && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	first := end
	for first-1 > title && strings.TrimSpace(lines[first-1]) != "" {
		first--
	}
	var opts []string
	for i := first; i <= end; i++ {
		m := trustOptionRe.FindStringSubmatch(lines[i])
		if m == nil || (m[1] != "") != (i == first) {
			return d, false
		}
		opts = append(opts, collapse(m[2]))
	}
	yes := 0
	for _, o := range opts {
		if strings.HasPrefix(o, "Yes") {
			yes++
		}
	}
	if len(opts) < 2 || len(opts) > 4 || yes != 1 {
		return d, false
	}
	// Between the title and the choices: the folder, then what the CLI
	// says about it.
	var said []string
	for i := title + 1; i < first; i++ {
		if l := collapse(learnMoreRe.ReplaceAllString(lines[i], "")); l != "" {
			if d.Detail == "" {
				d.Detail = l
				continue
			}
			said = append(said, l)
		}
	}
	if d.Detail == "" || len(said) > maxWhyLines {
		return d, false
	}
	d.Tool, d.Prompt, d.Options, d.Description = trustTool, trustTitle, opts, strings.Join(said, " ")
	return d, true
}

// selectHints end the key hints of the CLI's other dialogs (a question, the
// folder trust prompt), which also offer "esc to cancel".
var selectHints = []string{" to navigate", " to select", " to confirm", " to toggle", " to switch"}

// permFooter reports whether l is the line of key hints under a permission
// dialog: it offers "esc to cancel" (the plan dialog its editor instead) and
// none of the hints of a list to choose from.
func permFooter(l string) bool {
	if strings.Contains(strings.ToLower(l), planHint) {
		return true
	}
	cancel := false
	for _, h := range hints(l) {
		if h == "esc to cancel" {
			cancel = true
		}
		for _, s := range selectHints {
			if strings.HasSuffix(h, s) {
				return false
			}
		}
	}
	return cancel
}

// parsePermissionDialog reads a permission prompt off captured pane lines
// (ANSI may be present). ok is false when none is on screen.
func parsePermissionDialog(raw []string) (d permDialog, ok bool) {
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = strings.TrimRight(strings.ReplaceAll(stripANSI(l), " ", " "), " ")
	}
	if t, ok := parseTrustDialog(lines); ok {
		return t, true
	}
	footer := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if permFooter(lines[i]) {
			footer = i
			break
		}
	}
	if footer < 0 {
		return d, false
	}
	// Options run upward from the footer to "1."; unnumbered lines between
	// two options continue the one above them.
	var opts []string
	var cont []string
	first := -1
	want := -1
	for i := footer - 1; i >= 0; i-- {
		l := lines[i]
		if strings.TrimSpace(l) == "" {
			if len(opts) > 0 || len(cont) > 0 {
				break
			}
			continue
		}
		m := permOptionRe.FindStringSubmatch(l)
		if m == nil {
			cont = append([]string{strings.TrimSpace(l)}, cont...)
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if want < 0 {
			want = n
		}
		if n != want {
			return d, false
		}
		text := collapse(strings.Join(append([]string{m[2]}, cont...), " "))
		opts = append([]string{optionHintRe.ReplaceAllString(text, "")}, opts...)
		cont = nil
		first = i
		want--
		if n == 1 {
			break
		}
	}
	if first < 0 || want != 0 || len(opts) < 2 || !strings.HasPrefix(opts[0], "Yes") {
		return d, false
	}
	d.Options = opts
	// The options name the plan dialog whatever is read above them: its
	// header may have scrolled out of view.
	plan := planOptions(opts)
	if plan {
		d.Tool = "Plan approval"
	}
	// The prompt is the text just above the options.
	p := first - 1
	for p >= 0 && strings.TrimSpace(lines[p]) == "" {
		p--
	}
	if p >= 0 && strings.HasSuffix(strings.TrimSpace(lines[p]), "?") {
		d.Prompt = collapse(lines[p])
	}
	// Detail sits between the two ╌ rules nearest above the prompt; header
	// and description between the ─ rule above that and the first ╌ rule.
	// A plan dialog owns the screen, and its box starts as far above the
	// question as the pane is tall.
	reach := 60
	if plan {
		reach = len(lines)
	}
	close, open := -1, -1
	for i := p; i >= 0 && i > p-reach; i-- {
		if detailRuleRe.MatchString(lines[i]) {
			if close < 0 {
				close = i
			} else {
				open = i
				break
			}
		}
	}
	if open < 0 {
		// No detail block: the header is whatever follows the rule above.
		for i := p; i >= 0 && i > p-10; i-- {
			if fullRuleRe.MatchString(lines[i]) {
				open = i
				break
			}
		}
		if open < 0 {
			return d, true
		}
		var head []string
		for _, l := range lines[open+1 : p] {
			if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "Tip:") {
				head = append(head, collapse(l))
			}
		}
		if t, desc := splitHead(head); t != "" && !plan {
			d.Tool, d.Description = t, desc
		}
		if plan && close >= 0 && close < open {
			// One rule only: the plan runs past its box, and what shows
			// between that rule and the one above the question is its start.
			var start []string
			for _, l := range lines[close+1 : open] {
				if t := strings.TrimSpace(l); t != "" {
					start = append(start, t)
				}
			}
			d.Detail, d.partial = strings.Join(start, "\n"), len(start) > 0
		}
		return d, true
	}
	var detail []string
	for _, l := range lines[open+1 : close] {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		detail = append(detail, strings.TrimSpace(strings.TrimPrefix(t, "│")))
	}
	d.Detail = strings.Join(detail, "\n")
	top := open
	for i := open - 1; i >= 0 && i > open-8; i-- {
		if fullRuleRe.MatchString(lines[i]) {
			break
		}
		top = i
	}
	var head []string
	for _, l := range lines[top:open] {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "Tip:") {
			head = append(head, collapse(l))
		}
	}
	if t, desc := splitHead(head); t != "" {
		d.Tool, d.Description = t, desc
	}
	if plan {
		d.Tool = "Plan approval"
	}
	// Between the detail and the question the CLI says why it asks, when a
	// rule or a check of its own made it ask.
	var why []string
	for _, l := range lines[close+1 : p] {
		t := strings.TrimSpace(l)
		if t == "" || fullRuleRe.MatchString(l) || strings.HasPrefix(t, "/permissions ") {
			continue
		}
		why = append(why, collapse(l))
	}
	// More than a few lines is not a reason: the rules found belong to
	// something further up the screen.
	if len(why) > 0 && len(why) <= maxWhyLines {
		if d.Description != "" {
			d.Description += "\n"
		}
		d.Description += strings.Join(why, "\n")
	}
	return d, true
}

// splitHead names the dialog from its header lines.
func splitHead(head []string) (tool, desc string) {
	if len(head) == 0 {
		return "", ""
	}
	tool = head[0]
	if strings.HasPrefix(tool, "Ready to code") {
		tool = "Plan approval"
	}
	return tool, strings.Join(head[1:], " ")
}

// planOptions reports whether the options are the plan approval dialog's,
// for when its header has scrolled out of view.
func planOptions(opts []string) bool {
	for _, o := range opts {
		if strings.Contains(o, "manually approve edits") || strings.HasPrefix(o, "Tell Claude what to change") {
			return true
		}
	}
	return false
}

// hash identifies one drawing of the dialog, so a new prompt with the same
// options still reads as new.
func (d permDialog) hash() string {
	h := sha256.New()
	for _, s := range []string{d.Tool, d.Description, d.Detail, d.Prompt} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	for _, o := range d.Options {
		h.Write([]byte(o))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// screenReader returns the provider's own screen reader, if it has one.
func (r *Registry) screenReader(prov string) (provider.ScreenReader, bool) {
	p, ok := r.Provider(prov)
	if !ok {
		return nil, false
	}
	sr, ok := p.(provider.ScreenReader)
	return sr, ok
}

// plainLines strips terminal escape sequences from captured pane lines.
func plainLines(raw []string) []string {
	out := make([]string, len(raw))
	for i, l := range raw {
		out[i] = stripANSI(l)
	}
	return out
}

// neutral is the dialog as a provider's screen reader describes one.
func (d permDialog) neutral() provider.Dialog {
	return provider.Dialog{Tool: d.Tool, Description: d.Description, Detail: d.Detail, Prompt: d.Prompt, Options: d.Options}
}

// dialogOn reads the prompt a session's pane shows, with the provider's own
// screen reader when it has one.
func (r *Registry) dialogOn(s Session, lines []string) (permDialog, bool) {
	sr, ok := r.screenReader(s.Provider)
	if !ok {
		return parsePermissionDialog(lines)
	}
	d := sr.ReadScreen(plainLines(lines)).Dialog
	if d == nil {
		return permDialog{}, false
	}
	return permDialog{Tool: d.Tool, Description: d.Description, Detail: d.Detail, Prompt: d.Prompt, Options: d.Options}, true
}

// recoverPermission publishes the dialog drawn on scr as a recovered
// permission request for the session, replacing an earlier recovered one
// whose screen changed, and clears a recovered request whose dialog is gone.
func (r *Registry) recoverPermission(key string, scr *term.Screen) {
	s, ok := r.Get(key)
	if !ok || !s.Controllable {
		return
	}
	d, shown := r.dialogOn(s, scr.Lines)
	cur := r.perm.recoveredFor(key)
	if !shown {
		if cur != nil {
			r.perm.dropRecovered(cur.ID, "gone")
		}
		return
	}
	id := "screen:" + key + ":" + d.hash()
	if cur != nil {
		if cur.ID == id {
			return
		}
		r.perm.dropRecovered(cur.ID, "replaced")
	}
	req := PermissionRequest{ID: id, SessionKey: key, ToolName: d.Tool, Cwd: s.Cwd, CreatedAt: time.Now(), Recovered: true, Prompt: d.Prompt, Description: d.Description, Detail: d.Detail, Options: d.Options}
	if d.Tool == "Plan approval" {
		// The dialog shows a window onto the plan; the file has all of it.
		if plan, err := readPlan(planFile(scr.Lines), s.Cwd, r.plansDirs(s)); err == nil && plan != "" {
			req.Detail = plan
			req.Description = "The full plan, from the plan file."
		} else {
			r.log.Warn("plan file not read", "session", key, "err", err)
			if d.partial {
				req.Description = "The start of the plan, as the terminal shows it."
			}
		}
	}
	r.perm.addRecovered(req)
	if s.Status != transcript.StatusWaitingPermission {
		r.SetStatusVia(key, transcript.StatusWaitingPermission, "dialog on screen")
	}
	// Without a hook the screen is the first to know of this prompt; with
	// one, the notice has gone out and the gate drops this.
	r.gate.Permission(key, d.Tool)
	r.log.Info("permission dialog recovered", "session", key, "id", id, "tool", d.Tool, "options", len(d.Options), "detail_bytes", len(req.Detail))
}

// RecoverPermissionSoon reads the session's pane shortly after a prompt the
// daemon chose not to hold (the plan approval dialog), so the card reaches
// the phone without waiting for the next scan tick.
func (r *Registry) RecoverPermissionSoon(key string) {
	go func() {
		for _, wait := range []time.Duration{700 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second} {
			time.Sleep(wait)
			r.mu.RLock()
			s, ok := r.sessions[key]
			busy := r.answering[key]
			r.mu.RUnlock()
			if !ok || busy || !s.Controllable || s.PaneID == "" {
				return
			}
			scr, err := r.tm.Capture(context.Background(), s.PaneID, 0)
			if err != nil {
				return
			}
			r.recoverPermission(key, scr)
			if r.perm.recoveredFor(key) != nil {
				return
			}
		}
	}()
}

// scanScreens runs from the scan tick for running controllable sessions of
// providers whose screen the daemon reads: one capture each feeds the mode bar, question recovery and
// permission dialog recovery.
func (r *Registry) scanScreens(ctx context.Context) {
	r.mu.RLock()
	type target struct {
		key, pane string
		question  bool
	}
	var ts []target
	for k, s := range r.sessions {
		if !r.caps(s.Provider).Screen || !s.Running || !s.Controllable || s.PaneID == "" || r.answering[k] {
			continue
		}
		ts = append(ts, target{k, s.PaneID, s.Question == nil && s.Status == transcript.StatusWaitingInput})
	}
	r.mu.RUnlock()
	for _, t := range ts {
		scr, err := r.tm.Capture(ctx, t.pane, 0)
		if err != nil {
			continue
		}
		r.readScreen(t.key, scr, t.question)
	}
}

// readScreen applies what one capture of a session's pane shows.
func (r *Registry) readScreen(key string, scr *term.Screen, question bool) {
	if s, ok := r.Get(key); ok {
		if sr, ok := r.screenReader(s.Provider); ok {
			r.applyScreen(s, sr.ReadScreen(plainLines(scr.Lines)), scr)
			return
		}
	}
	if m, ok := parseModeLine(scr.Lines); ok {
		r.SetPermissionMode(key, m)
	}
	r.setFooterShells(key, parseShells(scr.Lines))
	r.SetQueued(key, parseQueued(scr.Lines))
	if r.perm.hasHookPending(key) {
		return // the terminal draws nothing while the hook is held
	}
	r.recoverPermission(key, scr)
	if question {
		r.recoverFromScreen(key, "", scr)
	}
}

// applyScreen applies what a provider's screen reader saw: the mode, a
// prompt waiting for an answer, and whether the CLI is working.
//
// The status matters because not every turn end reaches a hook: a turn the
// user cancels, or one that ends on a refused command, stops without one.
// A hook and a capture can also cross (the CLI redraws a moment after its
// hook returns), so a status is only taken from the screen when two captures
// in a row agree on it and the session has been quiet for screenSettle; a
// prompt that has closed is the exception, since the screen was the only
// source for it.
func (r *Registry) applyScreen(s Session, sc provider.Screen, scr *term.Screen) {
	key := s.Key
	if sc.Mode != "" && !s.Pending {
		r.SetPermissionMode(key, sc.Mode)
	}
	if r.perm.hasHookPending(key) {
		return
	}
	hadDialog := r.perm.recoveredFor(key) != nil
	r.recoverPermission(key, scr)
	r.mu.Lock()
	prev := r.screenStatus[key]
	r.screenStatus[key] = sc.Status
	r.mu.Unlock()
	if sc.Dialog != nil || sc.Status == "" {
		return
	}
	cur, ok := r.Get(key)
	if !ok || cur.Status == sc.Status || cur.Question != nil {
		return
	}
	closed := hadDialog || cur.Status == transcript.StatusWaitingPermission
	if !closed && (prev != sc.Status || time.Since(r.lastChange(cur)) < screenSettle) {
		return
	}
	if cur.Pending && sc.Status == transcript.StatusIdle {
		// The CLI is up and waits for its first prompt.
		if p, ok := r.Provider(cur.Provider); ok {
			cur.Title = "New " + p.Label() + " session"
			r.upsert(cur)
		}
	}
	r.SetStatusVia(key, sc.Status, "screen")
}

// screenSettle is how long after a session last changed a status read off
// its screen is not yet believed.
var screenSettle = 2 * time.Second
