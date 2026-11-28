package copilot

import (
	"path/filepath"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

const fixtureID = "114291b7-c6be-4be6-b65f-7824bd2aa4a0"

func TestConformance(t *testing.T) {
	providertest.Run(t, Provider{}, providertest.Fixture{
		Env:        []string{"COPILOT_HOME"},
		Transcript: filepath.Join("testdata", "events.jsonl"),
		StorePath:  filepath.Join("session-state", fixtureID, "events.jsonl"),
		SessionID:  fixtureID,
		Cwd:        "/home/me/proj",
		Files: map[string]string{
			filepath.Join("session-state", fixtureID, "workspace.yaml"): filepath.Join("testdata", "workspace.yaml"),
		},
		EventTypes: []string{"meta", "user", "status", "tool.use", "tool.result", "assistant.thinking", "assistant.text", "status"},
		// A hook file of the user's own, next to ours.
		ConfigPath: filepath.Join("hooks", "lint.json"),
		Config:     `{"version":1,"hooks":{"postToolUse":[{"type":"command","bash":"./scripts/lint.sh","matcher":"bash"}]}}`,
		Hooks: []providertest.HookCase{
			{Name: "session start", Body: hook("sessionStart", `,"source":"new","initialPrompt":"go"`), Kind: provider.HookSessionStart, SessionID: fixtureID},
			{Name: "prompt", Body: hook("userPromptSubmitted", `,"prompt":"go"`), Kind: provider.HookPrompt, SessionID: fixtureID},
			{Name: "turn end", Body: hook("agentStop", `,"transcriptPath":"/home/me/.copilot/session-state/`+fixtureID+`/events.jsonl","stopReason":"end_turn","stop_hook_active":false`), Kind: provider.HookStop, SessionID: fixtureID},
			{Name: "session end", Body: hook("sessionEnd", `,"reason":"complete"`), Kind: provider.HookSessionEnd, SessionID: fixtureID},
			{Name: "permission prompt on screen", Body: hook("notification", `,"message":"Run command: touch a.txt","title":"Permission needed","hook_event_name":"Notification","notification_type":"permission_prompt"`), Kind: provider.HookWaitingPermission, SessionID: fixtureID},
			{Name: "another notification", Body: hook("notification", `,"notification_type":"agent_idle"`), Kind: "", SessionID: fixtureID},
			{Name: "permission request", Body: hook("permissionRequest", `,"hookName":"permissionRequest","toolName":"bash","toolInput":{"command":"touch a.txt"},"permissionSuggestions":[]`), Kind: provider.HookPermissionRequest, SessionID: fixtureID},
			{Name: "tool finished", Body: hook("postToolUse", `,"toolName":"bash"`), Kind: "", SessionID: fixtureID},
			// A payload that did not come through `porthole hook --event`.
			{Name: "no event name", Body: `{"sessionId":"` + fixtureID + `","cwd":"/home/me/proj","prompt":"go"}`, Kind: "", SessionID: fixtureID},
			{Name: "no session id", Body: `{"porthole_event":"agentStop"}`, Kind: "", SessionID: ""},
		},
	})
}
