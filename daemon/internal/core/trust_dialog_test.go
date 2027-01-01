package core

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Claude Code asks whether to trust a folder before it starts there: once
// for a folder it has not seen, and at every start in the home folder. It
// was taken for "not a permission dialog" and left alone, and a session
// started from the app stayed "starting" with nothing to answer.
func TestParseTrustDialog(t *testing.T) {
	want := []string{"No, exit", "Yes, I trust this folder"}
	cases := []struct {
		file, folder, said string
	}{
		{"trust_home_358.txt", "/home/dev", "This is your home folder, so Yes lasts for this session only. Files here can run code without asking."},
		{"trust_folder_358.txt", "/home/dev/newproj", "Files here can run code without asking."},
	}
	for _, c := range cases {
		d, ok := parsePermissionDialog(readLines(t, c.file))
		if !ok {
			t.Errorf("%s: not read", c.file)
			continue
		}
		if d.Tool != "Trust this folder" || d.Prompt != "Trust this folder?" || d.Detail != c.folder || d.Description != c.said || strings.Join(d.Options, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %+v", c.file, d)
		}
		// A plain allow and a plain deny, as a notification's buttons
		// give them, find their choice: No is the first, Yes the second.
		if i, err := optionFor(d.Options, "allow"); err != nil || i != 1 {
			t.Errorf("%s: allow is option %d, %v", c.file, i, err)
		}
		if i, err := optionFor(d.Options, "deny"); err != nil || i != 0 {
			t.Errorf("%s: deny is option %d, %v", c.file, i, err)
		}
	}

	lines := readLines(t, "trust_home_358.txt")
	moved := make([]string, len(lines))
	for i, l := range lines {
		switch {
		case strings.Contains(l, "❯ No, exit"):
			l = strings.Replace(l, "❯ No, exit", "  No, exit", 1)
		case strings.Contains(l, "  Yes, I trust"):
			l = strings.Replace(l, "  Yes, I trust", "❯ Yes, I trust", 1)
		}
		moved[i] = l
	}
	if _, ok := parsePermissionDialog(moved); ok {
		t.Error("read with the pointer moved off the first choice: the keys that answer it would count from the wrong place")
	}
	// The same hints under something else are not this check.
	other := []string{" Pick a theme", "", " ❯ Dark", "   Light", "", " enter to confirm · esc to cancel"}
	if _, ok := parsePermissionDialog(other); ok {
		t.Error("another list with the same hints was read as the trust check")
	}
	untitled := []string{" Trust this folder?", "", " ❯ No, exit", "   Yes, I trust this folder", "", " enter to confirm · esc to cancel"}
	if _, ok := parsePermissionDialog(untitled); ok {
		t.Error("read without a folder to trust")
	}
}

// The check is up before any session exists, so it is the placeholder of a
// session the app started that shows it and is answered.
func TestTrustDialogOnASessionThatIsStarting(t *testing.T) {
	r := New(config.Default(), slog.New(slog.NewTextHandler(os.Stderr, nil)))
	var pending []PermissionRequest
	r.AddListener(listenerFuncs{pending: func(p PermissionRequest) { pending = append(pending, p) }})
	const key = "claude:pending:c%7"
	r.upsert(Session{Key: key, ID: "pending:c%7", Provider: "claude", Pending: true, Running: true, Controllable: true, PaneID: "c%7", Cwd: "/home/dev", Status: transcript.StatusBusy})
	r.recoverPermission(key, screenOf(readLines(t, "trust_home_358.txt")))
	if len(pending) != 1 {
		t.Fatalf("published %d requests", len(pending))
	}
	p := pending[0]
	if p.SessionKey != key || p.ToolName != "Trust this folder" || p.Detail != "/home/dev" || len(p.Options) != 2 || !p.Recovered {
		t.Errorf("request: %+v", p)
	}
	if s, _ := r.Get(key); s.Status != transcript.StatusWaitingPermission {
		t.Errorf("status %s", s.Status)
	}
}
