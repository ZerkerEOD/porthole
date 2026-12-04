package core

import (
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// A dead pane, a pane without a pid and a run window must never claim a
// CLI process; only the pane the CLI really runs under does.
func TestMapCLIProcsIgnoresDeadAndRunPanes(t *testing.T) {
	procs := map[int]proc.Process{
		1:   {PID: 1, PPID: 0, Name: "systemd"},
		100: {PID: 100, PPID: 1, Name: "fish"},
		101: {PID: 101, PPID: 100, Name: "claude", Args: "claude"},
		200: {PID: 200, PPID: 1, Name: "sh"},
		201: {PID: 201, PPID: 200, Name: "claude", Args: "claude -p"},
		300: {PID: 300, PPID: 1, Name: "claude", Args: "claude"},
		// The daemon's own: a CLI started to read usage off its screen.
		400: {PID: 400, PPID: 1, Name: "claude", Args: "claude"},
		401: {PID: 401, PPID: 400, Name: "claude", Args: "claude --child"},
	}
	panes := []term.Pane{
		{PaneID: "%1", PID: 100, SessionName: "main", WindowName: "main"},
		{PaneID: "%17", PID: 0, SessionName: "main", WindowName: "ph-run-abcd1234", Dead: true},
		{PaneID: "%18", PID: 0, SessionName: "main", WindowName: "other"},
		{PaneID: "%19", PID: 200, SessionName: "main", WindowName: "ph-run-ffff0000"},
		{PaneID: "%20", PID: 400, SessionName: "ph-usage-claude", WindowName: "ph-usage-claude"},
	}
	got := mapCLIProcs(panes, procs, provider.All())
	if len(got) != 3 {
		t.Fatalf("mapped %+v", got)
	}
	if got[101].pane.PaneID != "%1" {
		t.Fatalf("claude in a pane: %+v", got[101])
	}
	if got[201].pane.PaneID != "" {
		t.Fatalf("claude in a run window got a pane: %+v", got[201])
	}
	if got[300].pane.PaneID != "" {
		t.Fatalf("claude outside tmux got a pane: %+v", got[300])
	}
	for _, pid := range []int{400, 401} {
		if _, ok := got[pid]; ok {
			t.Fatalf("a CLI in a usage window was taken for a session: %+v", got[pid])
		}
	}
}
