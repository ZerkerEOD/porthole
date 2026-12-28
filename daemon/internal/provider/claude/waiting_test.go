package claude

import (
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// `claude agents --json` says what a waiting session waits for: seen from
// 2.1.358 are "permission prompt" (any approval, the plan dialog included),
// "input needed" (a question) and "dialog open".
func TestWaitingStatus(t *testing.T) {
	for waitingFor, want := range map[string]string{
		"permission prompt": transcript.StatusWaitingPermission,
		"Permission prompt": transcript.StatusWaitingPermission,
		"input needed":      transcript.StatusWaitingInput,
		"dialog open":       transcript.StatusWaitingInput,
		"":                  transcript.StatusWaitingInput,
	} {
		if got := waitingStatus(waitingFor); got != want {
			t.Errorf("%q: %s, want %s", waitingFor, got, want)
		}
	}
}

// Plans are kept under the home a process runs from, which an account
// switcher sets apart from the profile.
func TestPlansDirFollowsTheProcessHome(t *testing.T) {
	old := processHome
	processHome = func(pid int) string {
		if pid == 7 {
			return "/home/u/.local/share/swap/sessions/1"
		}
		return "/home/u/.claude"
	}
	clear := func() {
		homes.Lock()
		homes.m = nil
		homes.Unlock()
	}
	clear()
	t.Cleanup(func() {
		processHome = old
		clear()
	})
	p := Provider{}
	if got := p.PlansDir(7); got != "/home/u/.local/share/swap/sessions/1/plans" {
		t.Errorf("switched account: %q", got)
	}
	if got := p.PlansDir(8); got != "/home/u/.claude/plans" {
		t.Errorf("plain process: %q", got)
	}
	if got := p.PlansDir(0); got != "" {
		t.Errorf("no process: %q", got)
	}
}
