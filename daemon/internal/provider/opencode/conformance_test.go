package opencode

import (
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

func TestConformance(t *testing.T) {
	providertest.Run(t, Provider{}, providertest.Fixture{
		Env:       []string{"XDG_DATA_HOME", "XDG_STATE_HOME"},
		SessionID: fxSession,
		Cwd:       fxCwd,
		Seed: func(t *testing.T, home string) string {
			path, _ := seed(t, home)
			return ref(path, fxSession)
		},
		EventTypes: []string{
			// "run date": the approval is not in the database, only the call
			// and, once allowed, its result.
			"user", "status", "status", "assistant.thinking", "tool.use", "tool.result", "usage",
			"status", "assistant.thinking", "assistant.text", "usage", "status",
			// a prompt sent through the server
			"user", "status", "status", "assistant.thinking", "assistant.text", "usage", "status",
			// agent and model switched back and forth
			"meta", "meta", "model_switch", "model_switch", "meta", "model_switch",
			// a turn that was interrupted: no token count was recorded
			"user", "status", "status", "assistant.thinking", "status",
			// a question with two parts, answered
			"user", "status", "status", "assistant.thinking", "tool.use", "tool.result", "usage",
			"status", "assistant.thinking", "assistant.text", "usage", "status",
		},
	})
}
