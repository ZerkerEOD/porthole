package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func TestModelsFromTheCLIsCache(t *testing.T) {
	dir := t.TempDir()
	cache := `{"fetched_at":"2026-11-29T00:00:00Z","models":[
	 {"slug":"gpt-b","display_name":"GPT B","visibility":"list","priority":5,
	  "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"ultra"},{"effort":"x; rm"}]},
	 {"slug":"gpt-hidden","display_name":"Hidden","visibility":"hide","priority":1},
	 {"slug":"gpt-a","display_name":"GPT A","visibility":"list","priority":1,"supported_reasoning_levels":[]},
	 {"slug":"--flag","display_name":"Bad","visibility":"list","priority":2}
	]}`
	if err := os.WriteFile(filepath.Join(dir, modelsCacheFile), []byte(cache), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Provider{}.Models(t.Context(), provider.ModelEnv{ProfileDir: dir, Seen: []string{"gpt-old"}})
	want := []provider.Model{{ID: "gpt-a", Label: "GPT A"}, {ID: "gpt-b", Label: "GPT B", Efforts: []string{"low", "high", "ultra"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
}

// Before the CLI has fetched a list, the models of recent sessions stand in.
func TestModelsWithoutACache(t *testing.T) {
	for name, content := range map[string]string{"missing": "", "not json": "{", "empty": `{"models":[]}`} {
		dir := t.TempDir()
		if content != "" {
			if err := os.WriteFile(filepath.Join(dir, modelsCacheFile), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got := Provider{}.Models(t.Context(), provider.ModelEnv{ProfileDir: dir, Seen: []string{"gpt-x", "gpt-x", "gpt y", "gpt-z"}})
		if want := []provider.Model{{ID: "gpt-x"}, {ID: "gpt-z"}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: models = %+v, want %+v", name, got, want)
		}
	}
}
