package claude

import (
	"path/filepath"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

func TestConformance(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	hook := func(event, extra string) string {
		return `{"session_id":"` + id + `","transcript_path":"/home/me/.claude/projects/-home-me-proj/` + id + `.jsonl","cwd":"/home/me/proj","hook_event_name":"` + event + `"` + extra + `}`
	}
	providertest.Run(t, Provider{}, providertest.Fixture{
		Env:        []string{"CLAUDE_CONFIG_DIR"},
		Transcript: filepath.Join("testdata", "session.jsonl"),
		StorePath:  filepath.Join("projects", "-home-me-proj", id+".jsonl"),
		SessionID:  id,
		Cwd:        "/home/me/proj",
		ConfigPath: "settings.json",
		Config: `{
  "model": "opus",
  "hooks": {
    "Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "say done"}]}],
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "audit.sh", "timeout": 5}]}]
  },
  "permissions": {"allow": ["Bash(ls:*)"]}
}`,
		JSONConfig: true,
		Hooks: []providertest.HookCase{
			{Name: "session start", Body: hook("SessionStart", `,"source":"startup"`), Kind: provider.HookSessionStart, SessionID: id},
			{Name: "session end", Body: hook("SessionEnd", `,"reason":"exit"`), Kind: provider.HookSessionEnd, SessionID: id},
			{Name: "prompt", Body: hook("UserPromptSubmit", `,"prompt":"go","permission_mode":"plan"`), Kind: provider.HookPrompt, SessionID: id},
			{Name: "stop", Body: hook("Stop", ``), Kind: provider.HookStop, SessionID: id},
			{Name: "model switch", Body: hook("PostModelSwitch", ``), Kind: provider.HookModelSwitch, SessionID: id},
			{Name: "denied", Body: hook("PermissionDenied", `,"tool_name":"Bash"`), Kind: provider.HookDenied, SessionID: id},
			{Name: "permission prompt", Body: hook("Notification", `,"notification_type":"permission_prompt"`), Kind: provider.HookWaitingPermission, SessionID: id},
			{Name: "idle prompt", Body: hook("Notification", `,"notification_type":"idle_prompt","message":"waiting"`), Kind: provider.HookIdle, SessionID: id},
			{Name: "agent needs input", Body: hook("Notification", `,"notification_type":"agent_needs_input","message":"pick one"`), Kind: provider.HookWaitingInput, SessionID: id},
			{Name: "elicitation dialog", Body: hook("Notification", `,"notification_type":"elicitation_dialog","message":"fill this in"`), Kind: provider.HookWaitingInput, SessionID: id},
			{Name: "other notification", Body: hook("Notification", `,"notification_type":"auth_success"`), Kind: "", SessionID: id},
			{Name: "permission request", Body: hook("PermissionRequest", `,"tool_name":"Bash","tool_input":{"command":"ls"}`), Kind: provider.HookPermissionRequest, SessionID: id},
			{Name: "question", Body: hook("PermissionRequest", `,"tool_name":"AskUserQuestion","tool_input":{"questions":[]}`), Kind: provider.HookQuestion, SessionID: id},
			{Name: "plan", Body: hook("PermissionRequest", `,"tool_name":"ExitPlanMode","tool_input":{"plan":"x"}`), Kind: provider.HookPlanRequest, SessionID: id},
			{Name: "question answered", Body: hook("PostToolUse", `,"tool_name":"AskUserQuestion"`), Kind: provider.HookQuestionClosed, SessionID: id},
			{Name: "other tool finished", Body: hook("PostToolUse", `,"tool_name":"Bash"`), Kind: "", SessionID: id},
			{Name: "unknown event", Body: hook("SomethingNew", ``), Kind: "", SessionID: id},
			{Name: "no session id", Body: `{"transcript_path":"/x.jsonl","hook_event_name":"Stop"}`, Err: provider.ErrHookSession},
			{Name: "no transcript", Body: `{"session_id":"` + id + `","hook_event_name":"Stop"}`, Err: provider.ErrHookSession},
		},
	})
}

func TestDecodeHookCarriesDetail(t *testing.T) {
	ev, err := Provider{}.DecodeHook([]byte(`{"session_id":"s","transcript_path":"/t.jsonl","cwd":"/w","hook_event_name":"PermissionRequest","permission_mode":"acceptEdits","tool_name":"Write","tool_input":{"file_path":"/w/a.go"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if ev.TranscriptPath != "/t.jsonl" || ev.Cwd != "/w" || ev.Mode != "acceptEdits" || ev.Tool != "Write" || ev.ToolInput["file_path"] != "/w/a.go" || ev.Name != "PermissionRequest" {
		t.Fatalf("event = %+v", ev)
	}
	// Only a notice that waits for the user carries its text; a turn end
	// is announced under the session title.
	stop, _ := Provider{}.DecodeHook([]byte(`{"session_id":"s","transcript_path":"/t.jsonl","hook_event_name":"Stop","message":"x"}`))
	if stop.Message != "" {
		t.Fatalf("stop message = %q", stop.Message)
	}
}
