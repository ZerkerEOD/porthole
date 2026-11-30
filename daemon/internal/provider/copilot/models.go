package copilot

import (
	"context"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// efforts are the values of --reasoning-effort. Which of them a model
// takes is the CLI's to say; it refuses one that does not fit.
var efforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

var _ provider.ModelLister = Provider{}

// Models offers "auto" and the models recent sessions ran on. The CLI
// lists what an account can use only in its own /model dialog, and keeps
// no copy of that list on disk.
func (Provider) Models(_ context.Context, env provider.ModelEnv) []provider.Model {
	out := []provider.Model{{ID: "auto", Label: "Auto (Copilot picks)"}}
	return append(out, provider.SeenModels(env.Seen, 6, func(m string) bool { return m != "auto" && m != "none" })...)
}
