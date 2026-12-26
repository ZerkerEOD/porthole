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
