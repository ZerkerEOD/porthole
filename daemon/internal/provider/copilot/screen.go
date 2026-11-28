package copilot

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// What the terminal UI shows. Its last line is a bar while the CLI waits at
// its prompt, naming the mode:
//
//	← open sidebar · Plan · Manual Approval · / commands · ? help · tab next tab
//
// and a progress line while it works:
//
//	◉ Working · 1.5 KiB ctrl+c interrupt
//
// A prompt that waits for an answer is a box in place of the input:
//
//	╭──────────────────────────────────────────────╮
//	│ Create the requested probe file              │   what the model intends
//	│ ──────────────────────────────────────────── │
//	│ ╭──────────────────────────────────────────╮ │
//	│ │ touch probe-tui.txt                      │ │   the command, the folder
//	│ ╰──────────────────────────────────────────╯ │
//	│ Do you want to run this command?             │
//	│ ❯ 1. Yes                                     │
//	│   2. Yes, and don't ask again for `touch` …  │
//	│   3. No, and tell Copilot what to do … (Esc) │
//	│ ↑/↓ to navigate · enter to select · esc …    │
//	╰──────────────────────────────────────────────╯
//
// A permission request first goes to the hook, which the daemon may hold
// for the phone; the box appears when the hook gave no answer. The CLI
// draws its pickers (models, sessions) the same way, so only boxes that ask
// one of the questions below are read.

const (
	dialogHint = "↑/↓ to navigate"
	workHint   = "ctrl+c interrupt"
	barMark    = "open sidebar"
	trustAsk   = "Do you trust the files in this folder?"
	trustTool  = "Trust this folder"
)

var (
	optionRe = regexp.MustCompile(`^\s*(?:❯\s*)?(\d+)\.\s+(.*\S)\s*$`)
	innerRe  = regexp.MustCompile(`^[╭╰][─]+[╮╯]$`)
	ruleRe   = regexp.MustCompile(`^─{8,}$`)
	barModes = map[string]string{"Interactive": modeInteractive, "Plan": modePlan, "Autopilot": modeAutopilot}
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
	if d := readDialog(lines[:last+1]); d != nil {
		sc.Dialog = d
		return sc
	}
	bar := lines[last]
	switch {
	case strings.Contains(bar, workHint):
		sc.Status = transcript.StatusBusy
	case strings.Contains(bar, barMark):
		sc.Status = transcript.StatusIdle
		for _, tok := range strings.Split(bar, " · ") {
			if m, ok := barModes[strings.TrimSpace(tok)]; ok {
				sc.Mode = m
				break
			}
		}
	}
	return sc
}

// boxed returns the text of a line inside the dialog box, without its
// borders, and whether the line is inside one.
func boxed(l string) (string, bool) {
	t := strings.TrimSpace(l)
	if !strings.HasPrefix(t, "│") {
		return "", false
	}
	t = strings.TrimPrefix(t, "│")
	t = strings.TrimSuffix(strings.TrimRight(t, " "), "│")
	return strings.TrimSpace(t), true
}

// readDialog reads the box that ends the screen, if it asks for permission
// or for trust in the folder.
func readDialog(lines []string) *provider.Dialog {
	end := len(lines) - 1
	if end < 2 || !strings.HasPrefix(strings.TrimSpace(lines[end]), "╰") {
		return nil
	}
	// The box runs up from its bottom border to its top one.
	var body []string
	top := -1
	for i := end - 1; i >= 0 && i > end-80; i-- {
		t, ok := boxed(lines[i])
		if !ok {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "╭") {
				top = i
			}
			break
		}
		body = append([]string{t}, body...)
	}
	if top < 0 || len(body) < 4 || !strings.HasPrefix(body[len(body)-1], dialogHint) {
		return nil
	}
	body = body[:len(body)-1]
	// Options are the numbered lines that end the box; the question is the
	// line above them.
	first := -1
	var opts []string
	for i, l := range body {
		m := optionRe.FindStringSubmatch(l)
		switch {
		case m != nil:
			if n, _ := strconv.Atoi(m[1]); n != len(opts)+1 {
				first, opts = -1, nil
				continue
			}
			if first < 0 {
				first = i
			}
			opts = append(opts, m[2])
		case l == "":
		case len(opts) > 0:
			opts[len(opts)-1] += " " + l // a long option wraps
		}
	}
	if first < 1 || len(opts) < 2 {
		return nil
	}
	ask := first - 1
	for ask >= 0 && body[ask] == "" {
		ask--
	}
	if ask < 0 {
		return nil
	}
	d := &provider.Dialog{Prompt: body[ask], Options: opts}
	switch {
	case d.Prompt == trustAsk:
		d.Tool = trustTool
	case strings.HasPrefix(d.Prompt, "Do you want to "):
		d.Tool = "Permission"
		if strings.Contains(d.Prompt, "run this command") {
			d.Tool = "Command"
		}
	default:
		return nil // one of the CLI's own pickers
	}
	// Above the question: a title, a rule, then a framed detail and notes.
	var notes []string
	inner := false
	var detail []string
	for i, l := range body[:ask] {
		switch {
		case l == "" || ruleRe.MatchString(l):
		case innerRe.MatchString(l):
			inner = strings.HasPrefix(l, "╭")
		case inner:
			t, _ := boxed(l)
			detail = append(detail, t)
		case i == 0 && d.Tool != trustTool:
			d.Description = l
		case i == 0:
			// The trust box is titled "Confirm folder trust".
		default:
			notes = append(notes, l)
		}
	}
	d.Detail = strings.Join(detail, "\n")
	if len(notes) > 0 {
		d.Description = strings.TrimSpace(d.Description + " " + strings.Join(notes, " "))
	}
	return d
}

// DialogKeys implements provider.ScreenReader. A digit moves the cursor to
// that option wherever it was; Enter then chooses it.
func (Provider) DialogKeys(d provider.Dialog, option int) []string {
	switch {
	case option < 0:
		return []string{"Escape"}
	case option < 9:
		return []string{strconv.Itoa(option + 1), "Enter"}
	}
	keys := make([]string, 0, option+1)
	for i := 0; i < option; i++ {
		keys = append(keys, "Down")
	}
	return append(keys, "Enter")
}
