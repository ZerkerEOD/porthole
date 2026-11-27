package providertest

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// The fake has to keep the contract that the code tested with it relies on.
func TestFakeConformance(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path, err := (&Fake{ID: "fake", Home: t.TempDir()}).WriteTranscript("s1",
		transcript.Event{Type: transcript.TypeMeta, TS: ts, Meta: map[string]any{"cwd": "/home/me/proj", "title": "a session"}},
		transcript.Event{Type: transcript.TypeUser, TS: ts, Text: "hello"},
		transcript.Event{Type: transcript.TypeStatus, TS: ts, Status: transcript.StatusBusy},
		transcript.Event{Type: transcript.TypeText, TS: ts, Text: "hi"},
		transcript.Event{Type: transcript.TypeStatus, TS: ts, Status: transcript.StatusIdle},
	)
	if err != nil {
		t.Fatal(err)
	}
	p := FakeHooks{&Fake{ID: "fake", CapsV: provider.Caps{Hooks: true, PromptHook: true}}}
	Run(t, p, Fixture{
		Transcript: path,
		StorePath:  filepath.Join("sessions", "s1.jsonl"),
		SessionID:  "s1",
		Cwd:        "/home/me/proj",
		EventTypes: []string{"meta", "user", "status", "assistant.text", "status"},
		Hooks: []HookCase{
			{Name: "prompt", Body: `{"event":"prompt","session":"s1"}`, Kind: provider.HookPrompt, SessionID: "s1"},
			{Name: "permission", Body: `{"event":"permission_request","session":"s1","tool":"shell"}`, Kind: provider.HookPermissionRequest, SessionID: "s1"},
		},
	})
}
