package antigravity

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// screen loads a pane captured from the real CLI.
func screen(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "screens", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func TestReadScreenStatusAndMode(t *testing.T) {
	cases := []struct {
		name, status, mode string
	}{
		{"idle_auto", "idle", "auto"},
		{"mode_plan", "idle", "plan"},
		{"mode_default", "idle", "default"},
		{"mode_accept_edits", "idle", "accept-edits"},
		// Text in the input box hides the hint: the bar still names the mode
		// but nothing says whether the CLI is working.
		{"typed", "", "default"},
		{"working", "busy", "default"},
		{"after_declined", "idle", "default"},
		{"after_cancel", "idle", "default"},
		// At the prompt while a background command runs: the model will be
		// woken, so the session is not ready.
		{"background_task", "busy", "default"},
		{"plan_written", "idle", "plan"},
	}
	for _, c := range cases {
		sc := readScreen(screen(t, c.name))
		if sc.Dialog != nil {
			t.Errorf("%s: read a dialog %+v", c.name, sc.Dialog)
		}
		if sc.Status != c.status || sc.Mode != c.mode {
			t.Errorf("%s: status %q mode %q, want %q %q", c.name, sc.Status, sc.Mode, c.status, c.mode)
		}
	}
}

func TestReadScreenCommandApproval(t *testing.T) {
	want := &provider.Dialog{
		Tool:   "Command",
		Detail: "touch probe-a.txt",
		Prompt: "Run this command?",
		Options: []string{
			"Yes, run command",
			"Yes, and always allow in this conversation for commands that start with 'touch'",
			"Yes, and always allow for commands that start with 'touch' (Persist to settings.json)",
			"No, cancel",
		},
	}
	sc := readScreen(screen(t, "approval_command"))
	if !reflect.DeepEqual(sc.Dialog, want) {
		t.Fatalf("dialog = %+v\nwant     %+v", sc.Dialog, want)
	}
	if sc.Status != "" || sc.Mode != "default" {
		t.Errorf("status %q mode %q with a dialog open", sc.Status, sc.Mode)
	}
	// The cursor on another option changes nothing that is read.
	moved := readScreen(screen(t, "approval_cursor_moved")).Dialog
	if moved == nil || !reflect.DeepEqual(moved.Options, want.Options) || moved.Detail != "touch probe-b.txt" {
		t.Fatalf("with the cursor on option 4: %+v", moved)
	}
}

func TestReadScreenQuestion(t *testing.T) {
	d := readScreen(screen(t, "question")).Dialog
	want := &provider.Dialog{Tool: "Question", Prompt: "Question 1/1: Which colour do you prefer?", Options: []string{"Red", "Green", "Blue", "Write-in..."}}
	if !reflect.DeepEqual(d, want) {
		t.Fatalf("dialog = %+v\nwant     %+v", d, want)
	}
}

func TestReadScreenTrustCheck(t *testing.T) {
	sc := readScreen(screen(t, "trust"))
	want := &provider.Dialog{
		Tool:        "Trust this folder",
		Description: "Antigravity CLI requires permission to read, edit, and execute files here.",
		Detail:      "/home/me/proj",
		Prompt:      "Do you trust the contents of this project?",
		Options:     []string{"Yes, I trust this folder", "No, exit"},
	}
	if !reflect.DeepEqual(sc.Dialog, want) {
		t.Fatalf("dialog = %+v\nwant     %+v", sc.Dialog, want)
	}
	// The bar under the trust check shows a mode the session may not get.
	if sc.Mode != "" {
		t.Errorf("mode %q read under the trust check", sc.Mode)
	}
}

// The CLI's own menus are lists with the same key hints. They are not
// requests for approval and must not reach the phone as one.
func TestReadScreenIgnoresMenus(t *testing.T) {
	if d := readScreen(screen(t, "menu_theme")).Dialog; d != nil {
		t.Fatalf("the theme menu was read as a dialog: %+v", d)
	}
	menu := []string{
		"Select a model",
		strings.Repeat("─", 80),
		"> 1. Gemini 4 Neon",
		"  2. Gemini 4 Carbon",
		"  3. Gemini 3.8 Flash",
		"  ↑/↓ Navigate · enter Confirm",
		"esc to cancel                                Gemini 4 Neon · high",
	}
	if d := readScreen(menu).Dialog; d != nil {
		t.Fatalf("a numbered menu was read as a dialog: %+v", d)
	}
}

func TestReadScreenTolerant(t *testing.T) {
	for _, lines := range [][]string{
		nil,
		{""},
		{"", "", ""},
		{"$ ls", "main.go  notes.txt", "$ "},
		{"  ↑/↓ Navigate"},
		{"Requesting permission for:", "  ↑/↓ Navigate", "esc to cancel"},
		{"Requesting permission for:", "   rm -rf /", "Run this command?", "> 1. Yes, run command", "  ↑/↓ Navigate", "esc to cancel"},
		{"Requesting permission for:", "   ls", "Run this command?", "> 2. Yes", "  3. No", "  ↑/↓ Navigate"},
		{"Question 1/1: Pick", "  ↑/↓ Navigate"},
		{"Do you trust the contents of this project?", "> Yes, I trust this folder", "  ↑/↓ Navigate"},
	} {
		sc := readScreen(lines)
		if sc.Dialog != nil {
			t.Errorf("%q read as a dialog: %+v", lines, sc.Dialog)
		}
	}
	// A shell prompt is not the status bar.
	if sc := readScreen([]string{"me@host ~/proj · main · high load $"}); sc.Status != "" {
		t.Errorf("status %q from a shell prompt", sc.Status)
	}
	// A long option wraps onto the next line.
	wrapped := readScreen([]string{
		"Command", strings.Repeat("─", 60),
		"Requesting permission for:", "   git status -s", "Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start",
		"     with 'git status'",
		"  3. No, cancel",
		"  ↑/↓ Navigate · tab Amend",
		"esc to cancel                    Gemini 4 Neon · high",
	}).Dialog
	if wrapped == nil || len(wrapped.Options) != 3 || wrapped.Options[1] != "Yes, and always allow in this conversation for commands that start with 'git status'" {
		t.Fatalf("wrapped option: %+v", wrapped)
	}
}

func TestDialogKeys(t *testing.T) {
	p := Provider{}
	cmd := provider.Dialog{Tool: "Command", Options: []string{"Yes, run command", "Yes, and always", "No, cancel"}}
	trust := provider.Dialog{Tool: "Trust this folder", Options: []string{"Yes, I trust this folder", "No, exit"}}
	for _, c := range []struct {
		d      provider.Dialog
		option int
		want   []string
	}{
		{cmd, 0, []string{"1"}},
		{cmd, 2, []string{"3"}},
		{cmd, -1, []string{"Escape"}},
		{trust, 0, []string{"Enter"}},
		{trust, 1, []string{"Down", "Enter"}},
		{trust, -1, []string{"Escape"}},
	} {
		if got := p.DialogKeys(c.d, c.option); !reflect.DeepEqual(got, c.want) {
			t.Errorf("DialogKeys(%s, %d) = %q, want %q", c.d.Tool, c.option, got, c.want)
		}
	}
}
