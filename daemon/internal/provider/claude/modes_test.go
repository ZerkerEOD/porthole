package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func TestModesFromAHomesSettings(t *testing.T) {
	for name, tc := range map[string]struct{ settings, want string }{
		"no settings":                  {``, "default plan acceptEdits auto"},
		"nothing about modes":          {`{"model":"opus"}`, "default plan acceptEdits auto"},
		"auto switched off":            {`{"disableAutoMode":"disable"}`, "default plan acceptEdits"},
		"auto switched off, nested":    {`{"permissions":{"disableAutoMode":"disable"}}`, "default plan acceptEdits"},
		"a value the CLI ignores":      {`{"disableAutoMode":true}`, "default plan acceptEdits auto"},
		"starts in auto":               {`{"permissions":{"defaultMode":"auto"}}`, "auto default plan acceptEdits"},
		"starts in plan":               {`{"permissions":{"defaultMode":"plan"}}`, "plan default acceptEdits auto"},
		"starts in manual":             {`{"permissions":{"defaultMode":"manual"}}`, "default plan acceptEdits auto"},
		"starts in auto, which is off": {`{"disableAutoMode":"disable","permissions":{"defaultMode":"auto"}}`, "default plan acceptEdits"},
		"starts in one not offered":    {`{"permissions":{"defaultMode":"bypassPermissions"}}`, "default plan acceptEdits auto"},
	} {
		var doc map[string]any
		if tc.settings != "" {
			if err := json.Unmarshal([]byte(tc.settings), &doc); err != nil {
				t.Fatal(err)
			}
		}
		if got := strings.Join(modesFor(doc), " "); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestAnAgentsModes(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"disableAutoMode":"disable","permissions":{"defaultMode":"acceptEdits"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// From its home's settings.
	detected := Provider{agent: &provider.InstanceSpec{ID: "pod", Home: home}}
	if got := strings.Join(detected.Caps().Modes, " "); got != "acceptEdits default plan" {
		t.Errorf("detected: %s", got)
	}
	// What the owner lists wins, in the owner's order and the daemon's names.
	listed := Provider{agent: &provider.InstanceSpec{ID: "pod", Home: home, Modes: []string{"plan", "manual", "auto"}}}
	if got := strings.Join(listed.Caps().Modes, " "); got != "plan default auto" {
		t.Errorf("listed: %s", got)
	}
	// A home without settings has the CLI's own.
	fresh := Provider{agent: &provider.InstanceSpec{ID: "new", Home: filepath.Join(t.TempDir(), "none")}}
	if got := strings.Join(fresh.Caps().Modes, " "); got != "default plan acceptEdits auto" {
		t.Errorf("no settings: %s", got)
	}
}
