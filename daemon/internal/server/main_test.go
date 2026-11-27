package server

import (
	// The registry reads the provider registry when it is built; the tests
	// here exercise the real Claude and Codex integrations.
	_ "github.com/ZerkerEOD/porthole/daemon/internal/provider/all"
)
