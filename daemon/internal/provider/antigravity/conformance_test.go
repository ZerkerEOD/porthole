package antigravity

import (
	"path/filepath"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

const fixtureID = "4b013d62-f351-454f-b0f8-fd99ce328d3e"

// hookBody is a recorded hook payload with the event's own fields in extra.
func hookBody(event, extra string) string {
	return `{"artifactDirectoryPath":"/home/me/.gemini/antigravity-cli/brain/` + fixtureID + `","conversationId":"` + fixtureID + `","cwd":"/home/me/proj","hookEventName":"` + event + `","lastUserInput":"Reply with the single word: pong","modelName":"gemini-4-neon-high","transcriptPath":"/home/me/.gemini/antigravity-cli/brain/` + fixtureID + `/.system_generated/logs/transcript_full.jsonl","workspacePaths":["/home/me/proj"]` + extra + `}`
}

func TestConformance(t *testing.T) {
	providertest.Run(t, Provider{}, providertest.Fixture{
		Transcript: filepath.Join("testdata", "transcript_full.jsonl"),
		StorePath:  filepath.Join("antigravity-cli", "brain", fixtureID, ".system_generated", "logs", "transcript_full.jsonl"),
		SessionID:  fixtureID,
		Cwd:        "/home/me/proj",
		Files: map[string]string{
			filepath.Join("antigravity-cli", "jetbox_summaries_proto.pb"): filepath.Join("testdata", "jetbox_summaries_proto.pb"),
		},
		EventTypes: []string{
			"user", "status",
			"assistant.thinking", "tool.use", "tool.use", "usage", "tool.result", "tool.result",
			"assistant.thinking", "tool.use", "usage", "tool.result",
			"tool.use", "usage", "tool.result",
			"assistant.text", "usage", "status",
		},
		ConfigPath: filepath.Join("config", "hooks.json"),
		Config: `{
  "lint-checker": {
    "PostToolUse": [{"matcher": "run_command", "hooks": [{"type": "command", "command": "./scripts/lint.sh", "timeout": 10}]}]
  },
  "reminder": {
    "enabled": false,
    "PreInvocation": [{"type": "command", "command": "./scripts/reminder.sh"}],
    "Stop": [{"command": "say <done> & exit"}]
  }
}`,
		JSONConfig: true,
		Hooks: []providertest.HookCase{
			{Name: "session start", Body: hookBody("SessionStart", ``), Kind: provider.HookSessionStart, SessionID: fixtureID},
			{Name: "prompt", Body: hookBody("PreInvocation", `,"initialNumSteps":1,"invocationNum":0`), Kind: provider.HookPrompt, SessionID: fixtureID},
			{Name: "model call after a tool", Body: hookBody("PreInvocation", `,"initialNumSteps":3,"invocationNum":1`), Kind: "", SessionID: fixtureID},
			{Name: "after a model call", Body: hookBody("PostInvocation", `,"initialNumSteps":1,"invocationNum":0`), Kind: "", SessionID: fixtureID},
			{Name: "tool finished", Body: hookBody("PostToolUse", `,"error":"","stepIdx":2,"toolCall":{"args":{"CommandLine":"ls -la"},"id":"call_1","name":"run_command"}`), Kind: "", SessionID: fixtureID},
			{Name: "stop", Body: hookBody("Stop", `,"continuationActive":false,"error":"","executionNum":0,"fullyIdle":true,"terminationReason":"NO_TOOL_CALL"`), Kind: provider.HookStop, SessionID: fixtureID},
			{Name: "stop with a task still running", Body: hookBody("Stop", `,"continuationActive":false,"error":"","executionNum":0,"fullyIdle":false,"terminationReason":"NO_TOOL_CALL"`), Kind: "", SessionID: fixtureID},
			{Name: "unknown event", Body: hookBody("SomethingNew", ``), Kind: "", SessionID: fixtureID},
			{Name: "no conversation id", Body: `{"hookEventName":"Stop","fullyIdle":true}`, Kind: provider.HookStop, SessionID: ""},
		},
	})
}
