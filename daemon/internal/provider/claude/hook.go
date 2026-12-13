package claude

import (
	"encoding/json"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// hookInput is the common hook input (docs: code.claude.com/docs/en/hooks).
type hookInput struct {
	SessionID        string         `json:"session_id"`
	TranscriptPath   string         `json:"transcript_path"`
	Cwd              string         `json:"cwd"`
	HookEventName    string         `json:"hook_event_name"`
	PermissionMode   string         `json:"permission_mode"`
	ToolName         string         `json:"tool_name"`
	ToolInput        map[string]any `json:"tool_input"`
	NotificationType string         `json:"notification_type"`
	Message          string         `json:"message"`
}

// AskTool is the tool whose dialog asks the user questions.
const AskTool = "AskUserQuestion"

// ExitPlanTool opens the plan approval dialog.
const ExitPlanTool = "ExitPlanMode"

// LegacyHookRoute is the path `porthole hook` posts to; hooks installed
// before the per-provider routes existed run that command.
func (Provider) LegacyHookRoute() string { return "/hook" }

// DecodeHook maps a Claude Code hook payload to its neutral meaning.
func (Provider) DecodeHook(body []byte) (provider.HookEvent, error) {
	var h hookInput
	if json.Unmarshal(body, &h) != nil {
		return provider.HookEvent{}, provider.ErrHookPayload
	}
	if h.SessionID == "" || h.TranscriptPath == "" {
		return provider.HookEvent{}, provider.ErrHookSession
	}
	ev := provider.HookEvent{Name: h.HookEventName, Detail: h.NotificationType, SessionID: h.SessionID, TranscriptPath: h.TranscriptPath, Cwd: h.Cwd, Mode: h.PermissionMode, Tool: h.ToolName, ToolInput: h.ToolInput}
	switch h.HookEventName {
	case "SessionStart":
		ev.Kind = provider.HookSessionStart
	case "SessionEnd":
		ev.Kind = provider.HookSessionEnd
	case "UserPromptSubmit":
		ev.Kind = provider.HookPrompt
	case "Stop":
		ev.Kind = provider.HookStop
	case "PostModelSwitch":
		ev.Kind = provider.HookModelSwitch
	case "PermissionDenied":
		// Auto mode refused the call without a dialog; nothing to answer.
		ev.Kind = provider.HookDenied
	case "PostToolUse":
		if h.ToolName == AskTool {
			ev.Kind = provider.HookQuestionClosed
		}
	case "Notification":
		switch h.NotificationType {
		case "permission_prompt":
			ev.Kind = provider.HookWaitingPermission
		case "idle_prompt":
			// Sent once the prompt has been quiet for a minute, also while
			// background work runs. The turn is over; nothing is asked.
			ev.Kind = provider.HookIdle
		case "agent_needs_input", "elicitation_dialog":
			ev.Kind, ev.Message = provider.HookWaitingInput, h.Message
		}
	case "PermissionRequest":
		switch h.ToolName {
		case AskTool:
			// The CLI asks permission before it opens the question dialog;
			// the input carries the questions.
			ev.Kind = provider.HookQuestion
		case ExitPlanTool:
			// The plan dialog offers three choices and shows the plan; a hook
			// decision could only say yes or no.
			ev.Kind = provider.HookPlanRequest
		default:
			ev.Kind = provider.HookPermissionRequest
		}
	}
	return ev, nil
}

// EncodeDecision renders a PermissionRequest decision.
func (Provider) EncodeDecision(_ provider.HookEvent, behavior string) any {
	return map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName": "PermissionRequest",
			"decision":      map[string]any{"behavior": behavior},
		},
	}
}
