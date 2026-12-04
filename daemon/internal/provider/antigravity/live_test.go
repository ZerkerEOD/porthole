package antigravity

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
)

func usageFixture(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "usage_screen.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// The view as CLI 1.5.19 draws it for an account that has used nothing.
func TestParseUsageScreen(t *testing.T) {
	u, ok := parseUsageScreen(usageFixture(t))
	if !ok {
		t.Fatal("the view was not recognised")
	}
	var got []string
	for _, l := range u.Limits {
		if l.UsedPercent != 0 || l.Detail != "" || !l.ResetsAt.IsZero() {
			t.Errorf("limit %+v: want nothing used and no detail", l)
		}
		got = append(got, l.Label)
	}
	if want := "Gemini weekly|Gemini 5h|Claude and GPT weekly|Claude and GPT 5h"; strings.Join(got, "|") != want {
		t.Fatalf("limits = %q, want %q", got, want)
	}
	if u.Note == "" || u.RateLimits != nil {
		t.Fatalf("usage = %+v", u)
	}
}

// What is left is what the view states; the line under a bar is kept as it
// is written when it says something other than "Quota available". The
// wording of that line for a used-up limit is not known from a real
// account: these are stand-ins, and the parser does not depend on them.
func TestParseUsageScreenWithUse(t *testing.T) {
	lines := []string{
		"└ Models & Quota",
		"",
		"GEMINI MODELS",
		"  Models within this group: Gemini 4 Neon",
		"",
		"  Weekly Limit Remaining",
		"    [█████████████████████████                         ] 50.50%",
		"    Resets in 3d 4h",
		"",
		"  Five Hour Limit Remaining",
		"    [                                                  ] 0.00%",
		"    Quota exhausted · resets in 1h 12m",
		"",
		"OTHER MODELS",
		"  Daily Limit Remaining",
		"    [██████████████████████████████████████████████████] 100.00%",
		"",
		"  Monthly Limit Remaining",
		"    [not a bar] 250%",
	}
	u, ok := parseUsageScreen(lines)
	if !ok || len(u.Limits) != 3 {
		t.Fatalf("usage = %+v, %v", u, ok)
	}
	want := []provider.AccountLimit{
		{Label: "Gemini weekly", UsedPercent: 49.5, Detail: "Resets in 3d 4h"},
		{Label: "Gemini 5h", UsedPercent: 100, Detail: "Quota exhausted · resets in 1h 12m"},
		{Label: "Other daily", UsedPercent: 0},
	}
	for i, w := range want {
		if u.Limits[i] != w {
			t.Errorf("limit %d = %+v, want %+v", i, u.Limits[i], w)
		}
	}
	// Not the view, or the view with nothing in it yet.
	for name, ls := range map[string][]string{
		"the prompt":       {"> ", "? for shortcuts      auto · Gemini 4 Neon · high"},
		"the title only":   {"└ Models & Quota", "", "  Account: dev@example.com"},
		"a limit, no bar":  {"└ Models & Quota", "GEMINI MODELS", "  Weekly Limit Remaining"},
		"an empty screen":  nil,
		"usage in a reply": {"The Weekly Limit Remaining is", "    [████] 100.00%"},
	} {
		if u, ok := parseUsageScreen(ls); ok {
			t.Errorf("%s: read as usage: %+v", name, u)
		}
	}
}

// liveTmux is a tmux on a private server, and a stand-in CLI that draws
// the screens the real one does: the folder question when trust is set,
// then its prompt, then the usage view once "/usage" is entered.
func liveTmux(t *testing.T, trust bool, behave string) (provider.LiveUsageEnv, func(name string) bool) {
	t.Helper()
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	sock := "porthole-agy-" + filepath.Base(dir)
	wrap := filepath.Join(dir, "tmux")
	if err := os.WriteFile(wrap, []byte("#!/bin/sh\nexec '"+real+"' -L "+sock+" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(real, "-L", sock, "kill-server").Run() })
	fix, _ := filepath.Abs("testdata")
	bar := `printf '%s\n' '? for shortcuts                              auto · Gemini 4 Neon · high'`
	script := "#!/bin/sh\n"
	if trust {
		script += "cat '" + filepath.Join(fix, "screens", "trust.txt") + "'\nread -r _\nclear\n"
	}
	if behave != "" {
		script += behave + "\n"
	} else {
		script += "printf '> \\n'\n" + bar + "\nread -r cmd\n[ \"$cmd\" = /usage ] || exit 3\nclear\ncat '" + filepath.Join(fix, "usage_screen.txt") + "'\nsleep 60\n"
	}
	agy := filepath.Join(dir, "agy")
	if err := os.WriteFile(agy, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	tm := &tmux.Client{Binary: wrap}
	has := func(name string) bool { return tm.HasSession(context.Background(), name) }
	return provider.LiveUsageEnv{Binary: agy, Term: tm, WorkDir: filepath.Join(dir, "usage"), Account: "dev@example.com"}, has
}

func TestLiveUsageReadsTheUsageView(t *testing.T) {
	old := usagePoll
	usagePoll = 50 * time.Millisecond
	t.Cleanup(func() { usagePoll = old })
	for name, trust := range map[string]bool{"a folder already trusted": false, "the folder question first": true} {
		env, has := liveTmux(t, trust, "")
		u, err := Provider{}.LiveUsage(t.Context(), env)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(u.Limits) != 4 || u.Limits[0].Label != "Gemini weekly" || u.Limits[3].Label != "Claude and GPT 5h" {
			t.Fatalf("%s: limits = %+v", name, u.Limits)
		}
		// Nothing is left behind: no session, and the folder is still empty.
		if has(usageSession) {
			t.Errorf("%s: the session is still there", name)
		}
		dir := filepath.Join(env.WorkDir, Name)
		if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
			t.Errorf("%s: the folder holds %v (%v)", name, ents, err)
		}
		if fi, _ := os.Stat(dir); fi == nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: the folder is not private", name)
		}
	}
}

func TestLiveUsageFailures(t *testing.T) {
	oldPoll, oldTimeout := usagePoll, usageTimeout
	usagePoll, usageTimeout = 50*time.Millisecond, 1500*time.Millisecond
	t.Cleanup(func() { usagePoll, usageTimeout = oldPoll, oldTimeout })
	for name, c := range map[string]struct{ behave, want string }{
		"never reaches its prompt":            {"printf 'Welcome. You are currently not signed in.\\n'\nsleep 60", "did not reach its prompt"},
		"exits at once":                       {"exit 1", ""},
		"takes the command and shows nothing": {"printf '> \\n? for shortcuts                              auto · Gemini 4 Neon · high\\n'\nread -r _\nsleep 60", "did not show its usage"},
	} {
		env, has := liveTmux(t, false, c.behave)
		u, err := Provider{}.LiveUsage(t.Context(), env)
		if err == nil || errors.Is(err, provider.ErrNoLiveSource) || !strings.Contains(err.Error(), c.want) || len(u.Limits) != 0 {
			t.Errorf("%s: %+v, %v", name, u, err)
		}
		if has(usageSession) {
			t.Errorf("%s: the session is still there", name)
		}
	}
	// A folder that is not empty is not one to answer the trust question for.
	env, _ := liveTmux(t, true, "")
	dir := filepath.Join(env.WorkDir, Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("do things"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Provider{}).LiveUsage(t.Context(), env); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("a folder with a file in it: %v", err)
	}
	// Without tmux there is nowhere to start it: said, not failed.
	env.Term = nil
	if _, err := (Provider{}).LiveUsage(t.Context(), env); !errors.Is(err, provider.ErrNoLiveSource) {
		t.Errorf("no tmux: %v", err)
	}
}
