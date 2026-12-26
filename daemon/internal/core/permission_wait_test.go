package core

import (
	"log/slog"
	"os"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

const waitKey = "claude:s"

// scanSays stores what one scan read for the session, as scanWith does.
func scanSays(r *Registry, status string) Session {
	live := Session{Key: waitKey, ID: "s", Provider: "claude", Running: true, Controllable: true, PaneID: "%1", Status: status, listPermission: status == transcript.StatusWaitingPermission}
	r.finishLive(&live, "")
	s, _ := r.Get(waitKey)
	return s
}

func waitRegistry() *Registry {
	r := New(config.Default(), slog.New(slog.NewTextHandler(os.Stderr, nil)))
	r.upsert(Session{Key: waitKey, ID: "s", Provider: "claude", Running: true, Controllable: true, PaneID: "%1", Status: transcript.StatusBusy})
	return r
}

// The hook raises an approval before the CLI has drawn its dialog: the list
// still says busy then, and that must not take the status back. Once the
// list has reported the dialog, its busy means the dialog was answered at
// the keyboard.
func TestApprovalWaitFollowsTheList(t *testing.T) {
	r := waitRegistry()
	r.SetStatusVia(waitKey, transcript.StatusWaitingPermission, "permission request")
	for i := 0; i < 3; i++ {
		if s := scanSays(r, transcript.StatusBusy); s.Status != transcript.StatusWaitingPermission {
			t.Fatalf("scan %d: a busy list dropped an approval it never saw: %s", i, s.Status)
		}
	}
	if s := scanSays(r, transcript.StatusWaitingPermission); s.Status != transcript.StatusWaitingPermission || !s.listPermission {
		t.Fatalf("list reports the dialog: %+v", s)
	}
	// It keeps saying so: no change, whatever the hook adds in between.
	r.SetStatusVia(waitKey, transcript.StatusWaitingPermission, "hook Notification permission_prompt")
	if s := scanSays(r, transcript.StatusWaitingPermission); s.Status != transcript.StatusWaitingPermission {
		t.Fatalf("status %s", s.Status)
	}
	if s := scanSays(r, transcript.StatusBusy); s.Status != transcript.StatusBusy {
		t.Fatalf("answered at the keyboard, still %s", s.Status)
	}
}

// With the dialog read off the screen the card is what holds the status: the
// scan that still finds it keeps the wait, the next one lets it go.
func TestApprovalWaitWithACardOnScreen(t *testing.T) {
	r := waitRegistry()
	scanSays(r, transcript.StatusWaitingPermission)
	id := "screen:" + waitKey + ":x"
	r.perm.addRecovered(PermissionRequest{ID: id, SessionKey: waitKey, ToolName: "Bash command", Recovered: true})
	if s := scanSays(r, transcript.StatusBusy); s.Status != transcript.StatusWaitingPermission {
		t.Fatalf("card still open, status %s", s.Status)
	}
	r.perm.dropRecovered(id, "gone")
	if s := scanSays(r, transcript.StatusBusy); s.Status != transcript.StatusBusy {
		t.Fatalf("card gone and the list says busy, status %s", s.Status)
	}
}

// A card read off the screen goes when its session ends: the dialog went
// with the process, and a card left behind answers nothing.
func TestCardsGoWithTheirSession(t *testing.T) {
	r := waitRegistry()
	rec := &recorder{}
	r.AddListener(rec)
	other := "claude:other"
	r.upsert(Session{Key: other, ID: "other", Provider: "claude", Running: true, Status: transcript.StatusBusy})
	r.perm.addRecovered(PermissionRequest{ID: "screen:" + waitKey + ":x", SessionKey: waitKey, ToolName: "Bash command", Recovered: true})
	r.perm.addRecovered(PermissionRequest{ID: "screen:" + other + ":y", SessionKey: other, ToolName: "Bash command", Recovered: true})
	r.SetStatusVia(waitKey, transcript.StatusExited, "hook SessionEnd")
	if r.perm.recoveredFor(waitKey) != nil {
		t.Fatal("the ended session kept its card")
	}
	if r.perm.recoveredFor(other) == nil {
		t.Fatal("another session lost its card")
	}
	r.remove(other)
	if r.perm.recoveredFor(other) != nil {
		t.Fatal("a removed session kept its card")
	}
	if got := len(r.perm.Pending()); got != 0 {
		t.Fatalf("%d requests left", got)
	}
}
