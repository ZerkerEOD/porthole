package server

import (
	"os"
	"testing"

	// The registry reads the provider registry when it is built; the tests
	// here exercise the real Claude and Codex integrations.
	_ "github.com/ZerkerEOD/porthole/daemon/internal/provider/all"
)

// TestMain keeps every registry these tests build away from the Crabitty
// of the person running them: a registry would otherwise start its
// sessions there, in their own session service. Tests of the Crabitty
// terminal give a registry a client bound to a service of their own.
func TestMain(m *testing.M) {
	os.Setenv("PORTHOLE_NO_CRABITTY", "1")
	os.Exit(m.Run())
}
