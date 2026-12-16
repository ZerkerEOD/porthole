// Package all registers every built-in provider. Import it for its side
// effect wherever the full set is wanted: the daemon binary, and tests that
// exercise the real integrations.
package all

import (
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/antigravity"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/claude"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/codex"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/copilot"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/opencode"
)

func init() {
	// Order matters only when two providers match one process; see
	// provider.Register.
	provider.Register(claude.Provider{})
	provider.Register(codex.Provider{})
	provider.Register(antigravity.Provider{})
	provider.Register(copilot.Provider{})
	provider.Register(opencode.Provider{})
}
