package core

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

func readLines(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(b), "\n")
}

func TestParsePermissionDialogBash(t *testing.T) {
	d, ok := parsePermissionDialog(readLines(t, "perm_bash.txt"))
	if !ok {
		t.Fatal("dialog not found")
	}
	if d.Tool != "Bash command" || d.Description != "Create empty probe1.txt file in the repo" || d.Prompt != "Do you want to proceed?" {
		t.Errorf("head: %+v", d)
	}
	if !strings.HasPrefix(d.Detail, "touch /tmp/") || strings.Contains(d.Detail, "│") {
		t.Errorf("detail: %q", d.Detail)
	}
	want := []string{"Yes", "Yes, and always allow access to /tmp/claude-1000/-home-zerkereod-Programming-remote-teminal/eb738e68-21b8-4a51-9f86-7a16856106cf/scratchpad/qtest2/repo from this project", "Yes, and switch to auto mode", "No"}
	if strings.Join(d.Options, "|") != strings.Join(want, "|") {
		t.Errorf("options: %q", d.Options)
	}
}

func TestParsePermissionDialogWrite(t *testing.T) {
	d, ok := parsePermissionDialog(readLines(t, "perm_write.txt"))
	if !ok {
		t.Fatal("dialog not found")
	}
	if d.Tool != "Create file" || d.Description != "probe2.txt" || d.Prompt != "Do you want to create probe2.txt?" || d.Detail != "1 hi" {
		t.Errorf("%+v", d)
	}
	if len(d.Options) != 3 || d.Options[2] != "No" || !strings.HasPrefix(d.Options[1], "Yes, and switch to accept edits") {
		t.Errorf("options: %q", d.Options)
	}
}

func TestParsePermissionDialogPlan(t *testing.T) {
	d, ok := parsePermissionDialog(readLines(t, "perm_plan.txt"))
	if !ok {
		t.Fatal("dialog not found")
	}
	if d.Tool != "Plan approval" || d.Description != "Here is Claude's plan:" || !strings.HasSuffix(d.Prompt, "Would you like to proceed?") {
		t.Errorf("head: %+v", d)
	}
	if !strings.HasPrefix(d.Detail, "1. Create LICENSE") || !strings.Contains(d.Detail, "\n2. Verify") {
		t.Errorf("detail: %q", d.Detail)
	}
	want := []string{"Yes, and use auto mode", "Yes, manually approve edits", "Tell Claude what to change"}
	if strings.Join(d.Options, "|") != strings.Join(want, "|") {
		t.Errorf("options: %q", d.Options)
	}
}

func TestParsePermissionDialogIgnoresOtherScreens(t *testing.T) {
	// A question dialog and an idle prompt are not permission dialogs.
	for _, name := range []string{"mode_manual.ansi", "mode_plan.ansi"} {
		if _, ok := parsePermissionDialog(readLines(t, name)); ok {
			t.Errorf("%s parsed as a permission dialog", name)
		}
	}
	q := []string{"│ Which one?", "❯ 1. Red", "  2. Blue", "  3. Type something.", "Enter to select · Tab/Arrow keys to navigate · Esc to cancel"}
	if _, ok := parsePermissionDialog(q); ok {
		t.Error("question dialog parsed as a permission dialog")
	}
	if a, b := (permDialog{Prompt: "a", Options: []string{"Yes"}}).hash(), (permDialog{Prompt: "b", Options: []string{"Yes"}}).hash(); a == b {
		t.Error("hash must change with the prompt")
	}
}

func TestParsePermissionDialogScrolledPlan(t *testing.T) {
	lines := []string{
		"   - Not determined: whether this is that user's browser",
		"  ──────────────────────────────────────────────",
		"   Claude has written up a plan and is ready to execute. Would you like to proceed?",
		"   ❯ 1. Yes, and use auto mode",
		"     2. Yes, manually approve edits",
		"     3. Tell Claude what to change",
		"        shift+tab to approve with this feedback",
		"   ctrl+g to edit in Vim · ~/.claude/plans/x.md",
	}
	d, ok := parsePermissionDialog(lines)
	if !ok || d.Tool != "Plan approval" || len(d.Options) != 3 {
		t.Fatalf("%+v ok=%v", d, ok)
	}
}

func TestPlanFileFromFooterAndReadPlan(t *testing.T) {
	lines := readLines(t, "perm_plan.txt")
	if got := planFile(lines); got != "~/.claude/plans/logical-launching-origami.md" {
		t.Fatalf("plan file %q", got)
	}
	if planFile(readLines(t, "perm_bash.txt")) != "" {
		t.Fatal("a Bash dialog names no plan file")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	plans := filepath.Join(home, ".claude", "plans")
	if err := os.MkdirAll(plans, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plans, "x.md"), []byte("# Plan\n\n1. Do the thing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "secret.md"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readPlan("~/.claude/plans/x.md", "", []string{plans}); err != nil || got != "# Plan\n\n1. Do the thing" {
		t.Fatalf("plan %q %v", got, err)
	}
	if got, err := readPlan("~/secret.md", "", []string{plans}); err == nil || got != "" {
		t.Fatalf("a file outside the plans directory must not be read: %q", got)
	}
	if got, err := readPlan("~/.claude/plans/../secret.md", "", []string{plans}); err == nil || got != "" {
		t.Fatalf("traversal must not be read: %q", got)
	}
}

// A session started in the home folder shows its plan file relative to it:
// ".claude/plans/x.md". The path is read from the session's folder and is
// held to the plans directories like any other.
func TestReadPlanRelativeToTheSessionFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	plans := filepath.Join(home, ".claude", "plans")
	other := filepath.Join(home, "work")
	for _, d := range []string{plans, filepath.Join(other, ".claude", "plans")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, text := range map[string]string{
		filepath.Join(plans, "x.md"):                     "# Plan\n",
		filepath.Join(home, "secret.md"):                 "nope",
		filepath.Join(other, ".claude", "plans", "x.md"): "not a plan of this machine's agent",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	allowed := []string{plans}
	if got, err := readPlan(".claude/plans/x.md", home, allowed); err != nil || got != "# Plan" {
		t.Fatalf("plan %q %v", got, err)
	}
	if got, err := readPlan("plans/x.md", filepath.Join(home, ".claude"), allowed); err != nil || got != "# Plan" {
		t.Fatalf("from inside the home: %q %v", got, err)
	}
	refused := []struct{ path, cwd, why string }{
		{"secret.md", home, "a file outside the plans directory"},
		{".claude/plans/../../secret.md", home, "a path that climbs out"},
		{"../secret.md", plans, "a path that climbs out of the plans directory"},
		{".claude/plans/x.md", other, "a plans folder that is not the agent's"},
		{".claude/plans/x.md", "", "a relative path with no folder to start from"},
		{".claude/plans/x.md", "work", "a relative path from a relative folder"},
	}
	for _, c := range refused {
		if got, err := readPlan(c.path, c.cwd, allowed); err == nil || got != "" {
			t.Errorf("%s must not be read: %q", c.why, got)
		}
	}
	// Something that is not a file is not opened: a pipe would hold the
	// scan until a writer came.
	if err := os.Mkdir(filepath.Join(plans, "dir.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := readPlan(".claude/plans/dir.md", home, allowed); err == nil || got != "" {
		t.Errorf("a folder was read as a plan: %q", got)
	}
	if err := syscall.Mkfifo(filepath.Join(plans, "pipe.md"), 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readPlan(".claude/plans/pipe.md", home, allowed)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a pipe was read as a plan")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reading a pipe named as a plan blocked")
	}
}

// A plan longer than its box: only the upper rule is on screen. The card
// gets what shows of the plan, for when its file cannot be read.
func TestParsePermissionDialogLongPlan(t *testing.T) {
	lines := []string{
		"▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔",
		"   Ready to code?",
		"   Here is Claude's plan:",
		"",
		"  ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌",
		"   Retire the remote copies",
		"",
		"   1. List what each machine holds.",
		"   2. Compare against the archive.",
	}
	// A tall pane: the box starts further above the question than an
	// ordinary dialog's detail ever does.
	for i := 0; i < 70; i++ {
		lines = append(lines, "   "+strings.Repeat("more of the plan ", 3))
	}
	lines = append(lines,
		"  ────────────────────────────────",
		"   Would you like to proceed?",
		"",
		"   ❯ 1. Yes, and use auto mode",
		"     2. Yes, manually approve edits",
		"     3. Tell Claude what to change",
		"        shift+tab to approve with this feedback",
		"",
		"   ctrl+g to edit in Vim · .claude/plans/polymorphic-tinkering-bird.md · esc to cancel",
		"──────────────────────────────────",
	)
	d, ok := parsePermissionDialog(lines)
	if !ok || d.Tool != "Plan approval" || d.Prompt != "Would you like to proceed?" || len(d.Options) != 3 {
		t.Fatalf("%+v ok=%v", d, ok)
	}
	if !d.partial || !strings.HasPrefix(d.Detail, "Retire the remote copies\n1. List what each machine holds.\n2. Compare") || strings.Contains(d.Detail, "╌") || strings.Contains(d.Detail, "Would you like") {
		t.Errorf("partial %v detail %q", d.partial, d.Detail)
	}
	if got := planFile(lines); got != ".claude/plans/polymorphic-tinkering-bird.md" {
		t.Errorf("plan file %q", got)
	}
	// A plan that fits its box is all there, and is not marked as a start.
	if d, ok := parsePermissionDialog(readLines(t, "perm_plan_358.txt")); !ok || d.partial {
		t.Errorf("whole plan marked partial: ok %v", ok)
	}
	// With the box scrolled away there is no start to show.
	if d, ok := parsePermissionDialog(lines[40:]); !ok || d.partial || d.Detail != "" {
		t.Errorf("no rule on screen: ok %v partial %v detail %q", ok, d.partial, d.Detail)
	}
}

// The dialogs as Claude Code 2.1.358 draws them: key hints in lower case
// and another order, no bar in front of the detail.
func TestParsePermissionDialog358(t *testing.T) {
	d, ok := parsePermissionDialog(readLines(t, "perm_bash_358.txt"))
	if !ok {
		t.Fatal("Bash dialog not found")
	}
	if d.Tool != "Bash command" || d.Description != "Create empty probe1.txt file via touch" || d.Prompt != "Do you want to proceed?" {
		t.Errorf("head: %+v", d)
	}
	if d.Detail != "touch /tmp/claude-1000/s/723630630906/scratchpad/probe/repo/probe1.txt" {
		t.Errorf("detail: %q", d.Detail)
	}
	want := []string{"Yes", "Yes, and always allow access to /tmp/claude-1000/s/723630630906/scratchpad/probe/repo from this project", "Yes, and switch to auto mode", "No"}
	if strings.Join(d.Options, "|") != strings.Join(want, "|") {
		t.Errorf("options: %q", d.Options)
	}

	d, ok = parsePermissionDialog(readLines(t, "perm_write_358.txt"))
	if !ok {
		t.Fatal("Write dialog not found")
	}
	if d.Tool != "Create file" || d.Description != "note.txt" || d.Prompt != "Do you want to create note.txt?" || d.Detail != "1 hello" {
		t.Errorf("%+v", d)
	}
	if len(d.Options) != 3 || d.Options[0] != "Yes" || d.Options[2] != "No" {
		t.Errorf("options: %q", d.Options)
	}
}

// A rule that makes auto mode ask is named under the command; the card says
// so, without the hint that only works at the keyboard.
func TestParsePermissionDialogReason(t *testing.T) {
	d, ok := parsePermissionDialog(readLines(t, "perm_bash_rule_358.txt"))
	if !ok {
		t.Fatal("dialog not found")
	}
	if d.Tool != "Bash command" || d.Prompt != "Do you want to proceed?" || !strings.HasPrefix(d.Detail, "touch /tmp/") {
		t.Errorf("%+v", d)
	}
	if want := "Create empty file probe2.txt at the given path\nRule Bash(touch:*) from command line arguments overrides auto mode."; d.Description != want {
		t.Errorf("description %q", d.Description)
	}
	if strings.Join(d.Options, "|") != "Yes|No" {
		t.Errorf("options: %q", d.Options)
	}
	// Rules further up the screen are not a reason.
	lines := []string{"╌╌╌╌╌╌╌╌╌╌", " old detail", "╌╌╌╌╌╌╌╌╌╌", " a", " b", " c", " d", " e", " Do you want to proceed?", " ❯ 1. Yes", "   2. No", "", " esc to cancel"}
	if d, ok := parsePermissionDialog(lines); !ok || d.Description != "" {
		t.Errorf("ok %v description %q", ok, d.Description)
	}
}

func TestParsePermissionDialogPlan358(t *testing.T) {
	lines := readLines(t, "perm_plan_358.txt")
	d, ok := parsePermissionDialog(lines)
	if !ok {
		t.Fatal("dialog not found")
	}
	if d.Tool != "Plan approval" || d.Description != "Here is Claude's plan:" || d.Prompt != "Would you like to proceed?" {
		t.Errorf("head: %+v", d)
	}
	if !strings.HasPrefix(d.Detail, "Context: you asked for a README.md") || !strings.Contains(d.Detail, "\nVerify: ") {
		t.Errorf("detail: %q", d.Detail)
	}
	want := []string{"Yes, and use auto mode", "Yes, manually approve edits", "Tell Claude what to change"}
	if strings.Join(d.Options, "|") != strings.Join(want, "|") {
		t.Errorf("options: %q", d.Options)
	}
	if got := planFile(lines); got != "~/.claude/plans/plan-adding-a-readme-md-sunny-mitten.md" {
		t.Errorf("plan file %q", got)
	}
	for _, name := range []string{"perm_bash_358.txt", "perm_write_358.txt", "question_358.txt"} {
		if got := planFile(readLines(t, name)); got != "" {
			t.Errorf("%s names plan file %q", name, got)
		}
	}
}

func TestPermFooter(t *testing.T) {
	yes := []string{
		" Esc to cancel · Tab to amend",
		"Esc to cancel",
		" tab to amend · ctrl+x r to report unwanted prompt · esc to cancel",
		"   ctrl+g to edit in Vim · ~/.claude/plans/x.md",
		"   ctrl+g to edit in Vim · ~/.claude/plans/x.md · esc to cancel",
	}
	for _, l := range yes {
		if !permFooter(l) {
			t.Errorf("%q is a permission footer", l)
		}
	}
	// Dialogs to choose from offer "esc to cancel" too: a question whose
	// first option says Yes must not read as an approval.
	no := []string{
		"",
		"Enter to select · Tab/Arrow keys to navigate · Esc to cancel",
		"  ↑/↓ to navigate · enter to select · esc to cancel",
		"  ↑/↓ to navigate · ←/→ to switch · space to toggle · esc to cancel",
		" enter to confirm · esc to cancel",
		"  ⏵⏵ auto mode on (shift+tab to cycle) · esc to interrupt",
		"press esc to cancel the run",
	}
	for _, l := range no {
		if permFooter(l) {
			t.Errorf("%q is not a permission footer", l)
		}
	}
	q := []string{"  Ask · Go", "", "  Go ahead?", "  ❯ 1. Yes", "    2. No", "    3. Type something else", "", "  ↑/↓ to navigate · enter to select · esc to cancel"}
	if _, ok := parsePermissionDialog(q); ok {
		t.Error("question dialog parsed as a permission dialog")
	}
	for _, name := range []string{"question_358.txt", "question_tabs_358.ansi", "question_multi_358.ansi"} {
		if _, ok := parsePermissionDialog(readLines(t, name)); ok {
			t.Errorf("%s parsed as a permission dialog", name)
		}
	}
}

// planFake is a provider whose processes keep their plans under a home of
// their own.
type planFake struct {
	*providertest.Fake
	dirs map[int]string
}

func (p planFake) PlansDir(pid int) string { return p.dirs[pid] }

// A session started through an account switcher runs from a home that is
// not the profile it is listed under; its plans are in that home.
func TestPlansDirsIncludeTheProcessHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	swap := filepath.Join(home, ".local", "share", "swap", "sessions", "1", "plans")
	if err := os.MkdirAll(swap, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(swap, "x.md"), []byte("# Plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(home, ".claude")
	f := planFake{Fake: &providertest.Fake{ID: "fake", Home: t.TempDir()}, dirs: map[int]string{7: swap, 8: "relative/plans"}}
	r, _ := fakeRegistry(t, f)
	own := filepath.Join(profile, "plans")

	dirs := r.plansDirs(Session{Provider: "fake", PID: 7, Profile: profile})
	if len(dirs) != 2 || dirs[0] != swap || dirs[1] != own {
		t.Fatalf("dirs %q", dirs)
	}
	if got, err := readPlan("~/.local/share/swap/sessions/1/plans/x.md", "", dirs); err != nil || got != "# Plan" {
		t.Fatalf("plan %q %v", got, err)
	}
	// A process with no home of its own, one the provider cannot tell
	// (relative, so not taken), and a session that no longer runs.
	for _, s := range []Session{{Provider: "fake", PID: 9, Profile: profile}, {Provider: "fake", PID: 8, Profile: profile}, {Provider: "fake", Profile: profile}} {
		if dirs := r.plansDirs(s); len(dirs) != 1 || dirs[0] != own {
			t.Errorf("pid %d: dirs %q", s.PID, dirs)
		}
	}
	if _, err := readPlan("~/.local/share/swap/sessions/1/plans/x.md", "", r.plansDirs(Session{Provider: "fake", PID: 9, Profile: profile})); err == nil {
		t.Error("another process's plans were read")
	}
}
