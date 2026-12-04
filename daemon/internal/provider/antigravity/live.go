package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

var (
	_ provider.LiveUsageReader = Provider{}
	_ provider.LiveUsagePacer  = Provider{}
)

// The CLI has no command and keeps no file for the account's quota. It
// shows it in one place, the "/usage" view of a running session. So the
// quota is read there: the CLI is started in a tmux session nobody is
// attached to, in an empty directory of the daemon's own, "/usage" is
// typed, the view is read off the screen and the session is ended. No
// prompt is sent, so no conversation is created and no quota is used.
const (
	usageSession = provider.UsageWindowPrefix + Name
	usageCommand = "/usage"
	usageTitle   = "Models & Quota"
)

// How long the whole read may take, how often the screen is looked at, and
// how tall the pane is made so the view is not scrolled.
var (
	usageTimeout = 30 * time.Second
	usagePoll    = 300 * time.Millisecond
)

const usageRows = 120

// LiveUsagePace implements provider.LiveUsagePacer: this starts a program
// and signs it in, which takes seconds, so an answer is kept a quarter of
// an hour and asked for at most every two minutes.
func (Provider) LiveUsagePace() (keep, floor time.Duration) { return 15 * time.Minute, 2 * time.Minute }

var sgrRe = regexp.MustCompile("\x1b\\[[0-9;:?]*[A-Za-z]")

// LiveUsage implements provider.LiveUsageReader.
func (Provider) LiveUsage(ctx context.Context, env provider.LiveUsageEnv) (provider.AccountUsage, error) {
	tm := env.Term
	if tm == nil || !tm.Available(ctx) {
		return provider.AccountUsage{}, fmt.Errorf("%w: Antigravity shows its quota only inside a session. With tmux or Crabitty installed, Porthole reads it from there.", provider.ErrNoLiveSource)
	}
	if env.WorkDir == "" {
		return provider.AccountUsage{}, errors.New("no directory to start the CLI in")
	}
	// A directory of the daemon's own with nothing in it: the CLI asks
	// whether to trust the folder it starts in, and this is the one folder
	// that question can be answered for without asking the person.
	dir := filepath.Join(env.WorkDir, Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return provider.AccountUsage{}, errors.New("could not make a directory to start the CLI in")
	}
	if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
		return provider.AccountUsage{}, errors.New("the directory the CLI is started in is not empty")
	}
	ctx, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	_ = tm.CloseSession(ctx, usageSession) // one left by a daemon that was stopped mid-read
	pane, err := tm.NewSession(ctx, usageSession, usageSession, dir, []string{env.Binary})
	if err != nil {
		return provider.AccountUsage{}, errors.New("could not start the CLI in a terminal")
	}
	defer func() {
		end, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = tm.CloseSession(end, usageSession)
	}()
	_ = tm.Resize(ctx, pane, 160, usageRows)

	trusted, asked := false, false
	var last string
	for {
		select {
		case <-ctx.Done():
			if asked {
				return provider.AccountUsage{}, errors.New("the CLI did not show its usage in time")
			}
			return provider.AccountUsage{}, errors.New("the CLI did not reach its prompt in time; is it signed in?")
		case <-time.After(usagePoll):
		}
		scr, err := tm.Capture(ctx, pane, 0)
		if err != nil {
			if ctx.Err() != nil {
				continue // out of time: said above
			}
			return provider.AccountUsage{}, errors.New("the CLI exited before showing its usage")
		}
		lines := make([]string, len(scr.Lines))
		for i, l := range scr.Lines {
			lines[i] = sgrRe.ReplaceAllString(l, "")
		}
		sc := readScreen(lines)
		switch {
		case sc.Dialog != nil && sc.Dialog.Tool == trustTool:
			if !trusted {
				// The first choice, already selected, is to trust the folder.
				if len(sc.Dialog.Options) == 0 || !strings.Contains(strings.ToLower(sc.Dialog.Options[0]), "trust") {
					return provider.AccountUsage{}, errors.New("the CLI's folder question is not the one expected")
				}
				if err := tm.SendKeys(ctx, pane, []string{"Enter"}); err != nil {
					return provider.AccountUsage{}, errors.New("could not answer the CLI")
				}
				trusted = true
			}
		case sc.Dialog != nil:
			return provider.AccountUsage{}, errors.New("the CLI asked something else first: " + clipUsage(sc.Dialog.Tool, 60))
		case asked:
			// Read once the view has stopped changing.
			text := strings.Join(lines, "\n")
			if u, ok := parseUsageScreen(lines); ok && text == last {
				return u, nil
			}
			last = text
		case sc.Mode != "":
			// The status bar is there: the CLI is at its prompt.
			if err := tm.SendText(ctx, pane, usageCommand, true); err != nil {
				return provider.AccountUsage{}, errors.New("could not type into the CLI")
			}
			asked = true
		}
	}
}

var (
	usageGroupRe   = regexp.MustCompile(`^[A-Z][A-Z0-9 &/+.-]{2,60}$`)
	usageLimitRe   = regexp.MustCompile(`^\s+(\S.*\S)\s+Limit Remaining\s*$`)
	usagePercentRe = regexp.MustCompile(`\]\s*(\d{1,3}(?:\.\d+)?)%\s*$`)
)

// parseUsageScreen reads the "/usage" view: under each group of models, a
// weekly and a five-hour limit, each with a bar, the share that is left
// and a line saying when it comes back. ok is false while the view is not
// on the screen.
func parseUsageScreen(lines []string) (provider.AccountUsage, bool) {
	at := -1
	for i, l := range lines {
		if strings.Contains(l, usageTitle) {
			at = i
		}
	}
	if at < 0 {
		return provider.AccountUsage{}, false
	}
	u := provider.AccountUsage{Note: "Read from the CLI's own /usage view. Within a group, the models share both limits."}
	group, window := "", ""
	for i := at + 1; i < len(lines) && len(u.Limits) < 12; i++ {
		l := strings.TrimRight(lines[i], " ")
		switch {
		case usageGroupRe.MatchString(l):
			group, window = groupName(l), ""
		case usageLimitRe.MatchString(l):
			window = windowLabel(usageLimitRe.FindStringSubmatch(l)[1])
		case window != "":
			m := usagePercentRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			left, err := strconv.ParseFloat(m[1], 64)
			if err != nil || left > 100 {
				window = ""
				continue
			}
			lim := provider.AccountLimit{Label: strings.TrimSpace(group + " " + window), UsedPercent: 100 - left}
			// The line under the bar: "Quota available", or when it resets.
			if i+1 < len(lines) {
				if st := strings.TrimSpace(lines[i+1]); st != "" && !strings.EqualFold(st, "Quota available") && !usageLimitRe.MatchString(lines[i+1]) && !usageGroupRe.MatchString(st) {
					lim.Detail = clipUsage(st, 60)
				}
			}
			u.Limits = append(u.Limits, lim)
			window = ""
		}
	}
	return u, len(u.Limits) > 0
}

// groupName turns "CLAUDE AND GPT MODELS" into "Claude and GPT".
func groupName(heading string) string {
	words := strings.Fields(strings.TrimSuffix(strings.TrimSpace(heading), " MODELS"))
	for i, w := range words {
		switch {
		case w == "AND" || w == "OR":
			words[i] = strings.ToLower(w)
		case len(w) > 3:
			words[i] = w[:1] + strings.ToLower(w[1:])
		}
	}
	return strings.Join(words, " ")
}

// windowLabel turns "Weekly" and "Five Hour" into "weekly" and "5h".
func windowLabel(name string) string {
	switch strings.ToLower(strings.Join(strings.Fields(name), " ")) {
	case "five hour", "5 hour", "5-hour":
		return "5h"
	case "weekly":
		return "weekly"
	}
	return clipUsage(strings.ToLower(name), 20)
}

func clipUsage(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
