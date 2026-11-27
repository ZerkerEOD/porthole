package codex

import (
	"path/filepath"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

func TestConformance(t *testing.T) {
	const id = "019e0738-fdee-7f73-8499-2f32eb007778"
	providertest.Run(t, Provider{}, providertest.Fixture{
		Env:        []string{"CODEX_HOME"},
		Transcript: filepath.Join("testdata", "rollout.jsonl"),
		StorePath:  filepath.Join("sessions", "2026", "05", "08", "rollout-2026-05-08T10-53-56-"+id+".jsonl"),
		SessionID:  id,
		Cwd:        "/home/me/proj",
		EventTypes: []string{"meta", "model_switch", "meta", "user", "status", "assistant.thinking", "tool.use", "tool.result", "assistant.text", "usage", "status"},
		ConfigPath: "config.toml",
		Config:     "model = \"gpt-5\"\napproval_policy = \"on-request\"\n\n[tui]\nnotifications = true\n",
		Hooks: []providertest.HookCase{
			{Name: "turn complete", Body: `{"type":"agent-turn-complete","thread-id":"` + id + `","turn-id":"t1","cwd":"/home/me/proj","input-messages":["list files"],"last-assistant-message":"Two files."}`, Kind: provider.HookStop, SessionID: id},
			{Name: "no thread id", Body: `{"type":"agent-turn-complete"}`, Kind: provider.HookStop, SessionID: ""},
		},
	})
}

// The notify payload names no rollout file, so it can never register a
// session from a path the daemon has not checked.
func TestDecodeHookNeverCarriesAPath(t *testing.T) {
	ev, err := Provider{}.DecodeHook([]byte(`{"type":"agent-turn-complete","thread-id":"t","transcript_path":"/etc/passwd","last-assistant-message":"First line.\nSecond."}`))
	if err != nil {
		t.Fatal(err)
	}
	if ev.TranscriptPath != "" {
		t.Fatalf("transcript path = %q", ev.TranscriptPath)
	}
	if ev.Message != "First line." {
		t.Fatalf("message = %q", ev.Message)
	}
}

func TestInstallHooksReportsConflict(t *testing.T) {
	dir := t.TempDir()
	if err := writeFile(filepath.Join(dir, "config.toml"), "notify = [\"terminal-notifier\"]\n"); err != nil {
		t.Fatal(err)
	}
	_, _, err := Provider{}.InstallHooks(dir, "/usr/bin/porthole", provider.HookOptions{})
	if err == nil {
		t.Fatal("installed over another notify program")
	}
	if !isConflict(err) {
		t.Fatalf("err = %v, want a hook conflict", err)
	}
}
