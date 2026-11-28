package copilot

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
	for _, c := range []struct{ name, status, mode string }{
		{"idle", "idle", "interactive"},
		{"after_turn", "idle", "interactive"},
		{"mode_plan", "idle", "plan"},
		{"mode_autopilot", "idle", "autopilot"},
		{"after_interrupt", "idle", "interactive"},
		// While it works the bar is a progress line and names no mode.
		{"working", "busy", ""},
	} {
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
		Tool:        "Command",
		Description: "Create the requested probe file",
		Detail:      "touch probe-tui.txt",
		Prompt:      "Do you want to run this command?",
		Options: []string{
			"Yes",
			"Yes, and don't ask again for `touch` in this repo (/home/me/proj)",
			"No, and tell Copilot what to do differently (Esc to stop)",
		},
	}
	sc := readScreen(screen(t, "approval_command"))
	if !reflect.DeepEqual(sc.Dialog, want) {
		t.Fatalf("dialog = %+v\nwant     %+v", sc.Dialog, want)
	}
	if sc.Status != "" || sc.Mode != "" {
		t.Errorf("status %q mode %q with a dialog open", sc.Status, sc.Mode)
	}
	moved := readScreen(screen(t, "approval_cursor_moved")).Dialog
	if moved == nil || !reflect.DeepEqual(moved.Options, []string{"Yes", "Yes, and don't ask again for `touch` in this repo (/home/me/proj)", "No, and tell Copilot what to do differently (Esc to stop)"}) || moved.Detail != "touch probe-no.txt" {
		t.Fatalf("with the cursor on option 3: %+v", moved)
	}
}

func TestReadScreenTrustCheck(t *testing.T) {
	d := readScreen(screen(t, "trust")).Dialog
	if d == nil {
		t.Fatal("no dialog")
	}
	if d.Tool != "Trust this folder" || d.Detail != "/home/me/proj" || d.Prompt != "Do you trust the files in this folder?" {
		t.Fatalf("dialog = %+v", d)
	}
	if want := []string{"Yes", "Yes, and remember this folder for future sessions", "No (Esc)"}; !reflect.DeepEqual(d.Options, want) {
		t.Fatalf("options = %q", d.Options)
	}
	if !strings.HasPrefix(d.Description, "Copilot can read files in this folder") || !strings.Contains(d.Description, "Git commands run in this folder") {
		t.Errorf("description = %q", d.Description)
	}
}

// The CLI's pickers are boxes with the same key hints. They are not
// requests for approval.
func TestReadScreenIgnoresPickers(t *testing.T) {
	box := func(lines ...string) []string {
		out := []string{"╭" + strings.Repeat("─", 60) + "╮"}
		for _, l := range lines {
			out = append(out, "│ "+l+strings.Repeat(" ", 59-len([]rune(l)))+"│")
		}
		return append(out, "╰"+strings.Repeat("─", 60)+"╯")
	}
	picker := box("Select a model", strings.Repeat("─", 58), "", "Which model?", "", "❯ 1. Copilot Fusion", "  2. MAI Code 2 Flash", "", "↑/↓ to navigate · enter to select · esc to cancel")
	if d := readScreen(picker).Dialog; d != nil {
		t.Fatalf("a picker was read as a dialog: %+v", d)
	}
	for _, lines := range [][]string{
		nil, {""}, {"$ ls", "main.go"},
		box("Do you want to run this command?", "❯ 1. Yes", "↑/↓ to navigate · enter to select · esc to cancel"),
		box("Do you want to run this command?", "", "❯ 2. Yes", "  3. No", "", "↑/↓ to navigate · enter to select · esc to cancel"),
		box("x", "", "Do you want to run this command?", "", "❯ 1. Yes", "  2. No"),
		{"│ Do you want to run this command?", "│ ❯ 1. Yes", "│   2. No", "│ ↑/↓ to navigate · enter to select · esc to cancel"},
	} {
		if d := readScreen(lines).Dialog; d != nil {
			t.Errorf("%q read as a dialog: %+v", lines, d)
		}
	}
	// A well-formed one, to show the helper draws what the reader accepts.
	ok := box("List files", strings.Repeat("─", 58), "", "Do you want to run this command?", "", "❯ 1. Yes", "  2. No", "", "↑/↓ to navigate · enter to select · esc to cancel")
	if d := readScreen(ok).Dialog; d == nil || len(d.Options) != 2 || d.Description != "List files" {
		t.Fatalf("a drawn permission box: %+v", d)
	}
}

func TestDialogKeys(t *testing.T) {
	p := Provider{}
	d := provider.Dialog{Tool: "Command", Options: []string{"Yes", "Yes, and don't ask again", "No"}}
	for option, want := range map[int][]string{0: {"1", "Enter"}, 2: {"3", "Enter"}, -1: {"Escape"}} {
		if got := p.DialogKeys(d, option); !reflect.DeepEqual(got, want) {
			t.Errorf("DialogKeys(%d) = %q, want %q", option, got, want)
		}
	}
}
