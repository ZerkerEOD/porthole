package antigravity

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// What the terminal UI shows that nothing else reports. The last line of the
// screen is a status bar:
//
//	? for shortcuts                       accept-edits · Gemini 4 Neon · high
//	esc to cancel                                        Gemini 4 Neon · high
//	? for shortcuts            Gemini 4 Neon · high · 1 task(s) · /tasks
//
// On the left "? for shortcuts" while the CLI waits at an empty prompt and
// "esc to cancel" while it works or a dialog is open. On the right the mode
// (absent in the default mode), the model, the effort and, while background
// commands run, their count.
//
// A prompt that waits for an answer is a list above a line of key hints:
//
//	Command
//	─────────────────────────────────────
//	Requesting permission for:
//	   touch probe-a.txt
//	Run this command?
//	> 1. Yes, run command
//	  2. Yes, and always allow in this conversation for commands that …
//	  4. No, cancel
//	  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command
//	esc to cancel                                        Gemini 4 Neon · high
//
// The CLI draws the same kind of list for its own menus (models, settings,
// conversations). Only the three prompts below are read, so opening a menu
// at the keyboard never looks like a request for approval.

const (
	idleHint   = "? for shortcuts"
	busyHint   = "esc to cancel"
	listHint   = "↑/↓ Navigate"
	permMarker = "Requesting permission for:"
	trustLine  = "Do you trust the contents of this project?"
	trustTool  = "Trust this folder"
	askTool    = "Question"
)

var (
	numberedRe = regexp.MustCompile(`^\s*(?:>\s*)?(\d+)\.\s+(.*\S)\s*$`)
	questionRe = regexp.MustCompile(`^Question \d+/\d+: \S`)
	ruleRe     = regexp.MustCompile(`^\s*─{20,}\s*$`)
	gapRe      = regexp.MustCompile(`\s{2,}`)
	tasksRe    = regexp.MustCompile(`^\d+ task\(s\)$`)
	efforts    = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}
)

// ReadScreen implements provider.ScreenReader.
func (Provider) ReadScreen(lines []string) provider.Screen { return readScreen(lines) }

func readScreen(raw []string) provider.Screen {
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = strings.TrimRight(strings.ReplaceAll(l, " ", " "), " \t")
	}
	last := len(lines) - 1
	for last >= 0 && strings.TrimSpace(lines[last]) == "" {
		last--
	}
	if last < 0 {
		return provider.Screen{}
	}
	var sc provider.Screen
	bar := lines[last]
	left := strings.TrimSpace(bar)
	// The right-hand part is set off from the hint by a run of spaces.
	right := left
	if parts := gapRe.Split(left, -1); len(parts) > 0 {
		right = parts[len(parts)-1]
	}
	mode, effort, tasks := "", false, false
	for i, tok := range strings.Split(right, " · ") {
		tok = strings.TrimSpace(tok)
		switch {
		case i == 0 && (tok == modeAcceptEdits || tok == modePlan || tok == modeAuto):
			mode = tok
		case efforts[tok]:
			effort = true
		case tasksRe.MatchString(tok):
			tasks = true
		}
	}
	// Without a mode the bar still names the model and the effort; a line
	// that has neither is not the bar.
	if mode == "" && effort {
		mode = modeDefault
	}
	sc.Mode = mode

	if d := readDialog(lines[:last+1]); d != nil {
		sc.Dialog = d
		if d.Tool == trustTool {
			// The CLI has not applied its settings yet; the bar is not to
			// be believed.
			sc.Mode = ""
		}
		return sc
	}
	switch {
	case strings.HasPrefix(left, busyHint):
		sc.Status = transcript.StatusBusy
	case strings.HasPrefix(left, idleHint):
		// At the prompt, but a background command will wake the model.
		if tasks {
			sc.Status = transcript.StatusBusy
		} else {
			sc.Status = transcript.StatusIdle
		}
	}
	return sc
}

// readDialog finds one of the prompts the CLI waits on: a tool permission, a
// question from the model, or the folder trust check at start.
func readDialog(lines []string) *provider.Dialog {
	hint := -1
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-6; i-- {
		if strings.Contains(lines[i], listHint) {
			hint = i
			break
		}
	}
	if hint < 0 {
		return nil
	}
	// The dialog starts under the nearest rule above it, or at the top of
	// the screen (the trust check is drawn before anything else).
	top := 0
	for i := hint - 1; i >= 0 && i > hint-60; i-- {
		if ruleRe.MatchString(lines[i]) {
			top = i + 1
			break
		}
	}
	body := lines[top:hint]
	find := func(match func(string) bool) int {
		for i, l := range body {
			if match(strings.TrimSpace(l)) {
				return i
			}
		}
		return -1
	}
	if at := find(func(l string) bool { return l == trustLine }); at >= 0 {
		return trustDialog(body, at)
	}
	header := ""
	for i := top - 2; i >= 0 && i > top-5; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			header = t
			break
		}
	}
	if at := find(func(l string) bool { return l == permMarker }); at >= 0 {
		first, opts := numbered(body, at+1)
		if first < 0 {
			return nil
		}
		d := &provider.Dialog{Tool: header, Options: opts}
		// Between the marker and the options: what is asked for, then the
		// question.
		var detail []string
		for _, l := range body[at+1 : first] {
			if t := strings.TrimSpace(l); t != "" {
				detail = append(detail, t)
			}
		}
		if n := len(detail); n > 0 && strings.HasSuffix(detail[n-1], "?") {
			d.Prompt, detail = detail[n-1], detail[:n-1]
		}
		d.Detail = strings.Join(detail, "\n")
		if d.Tool == "" || len(d.Tool) > 40 {
			d.Tool = "Permission"
		}
		return d
	}
	if at := find(questionRe.MatchString); at >= 0 {
		first, opts := numbered(body, at+1)
		if first < 0 {
			return nil
		}
		prompt := []string{strings.TrimSpace(body[at])}
		for _, l := range body[at+1 : first] {
			if t := strings.TrimSpace(l); t != "" {
				prompt = append(prompt, t)
			}
		}
		return &provider.Dialog{Tool: askTool, Prompt: strings.Join(prompt, " "), Options: opts}
	}
	return nil
}

// numbered reads the options "1." to "n." that end the lines from index
// from on; an unnumbered line after an option continues it (a long option
// wraps). It returns the line of option 1, or -1 when the lines do not end
// in such a list.
func numbered(body []string, from int) (first int, opts []string) {
	first = -1
	for i := from; i < len(body); i++ {
		l := body[i]
		if strings.TrimSpace(l) == "" {
			continue
		}
		m := numberedRe.FindStringSubmatch(l)
		switch {
		case m != nil:
			if n, _ := strconv.Atoi(m[1]); n != len(opts)+1 {
				return -1, nil
			}
			if first < 0 {
				first = i
			}
			opts = append(opts, m[2])
		case len(opts) > 0:
			opts[len(opts)-1] += " " + strings.TrimSpace(l)
		}
	}
	if len(opts) < 2 {
		return -1, nil
	}
	return first, opts
}

// trustDialog reads the check the CLI makes the first time it is started in
// a folder: the folder, why it asks, and two unnumbered choices.
func trustDialog(body []string, at int) *provider.Dialog {
	d := &provider.Dialog{Tool: trustTool, Prompt: trustLine}
	for i := at - 1; i >= 0 && i >= at-3; i-- {
		if t := strings.TrimSpace(body[i]); strings.HasPrefix(t, "/") {
			d.Detail = t
			break
		}
	}
	started := false
	for _, l := range body[at+1:] {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, ">") {
			started = true
			t = strings.TrimSpace(t[1:])
		}
		if !started {
			d.Description = strings.TrimSpace(d.Description + " " + t)
			continue
		}
		d.Options = append(d.Options, t)
	}
	if len(d.Options) < 2 {
		return nil
	}
	return d
}

// DialogKeys implements provider.ScreenReader. A numbered option is chosen
// by its digit, which does not depend on where the cursor is; the trust
// check has no numbers and starts with the cursor on its first choice.
func (Provider) DialogKeys(d provider.Dialog, option int) []string {
	switch {
	case option < 0:
		return []string{"Escape"}
	case d.Tool != trustTool && option < 9:
		return []string{strconv.Itoa(option + 1)}
	}
	keys := make([]string, 0, option+1)
	for i := 0; i < option; i++ {
		keys = append(keys, "Down")
	}
	return append(keys, "Enter")
}
