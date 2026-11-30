package antigravity

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func TestParseModels(t *testing.T) {
	out := "Fetching available models...\n" +
		"gemini-4-neon-high\tGemini 4 Neon (High)\n" +
		"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
		"--model\tA flag\n" +
		"bad id\tSpaces\n" +
		"\n"
	want := []provider.Model{{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"}, {ID: "claude-opus-5-5-low", Label: "Claude Opus 5.5 (Low)"}}
	if got := parseModels([]byte(out)); !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
}

// The list comes from running the CLI; one that fails gives none.
func TestModelsRunsTheCLI(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "agy")
	if err := os.WriteFile(ok, []byte("#!/bin/sh\n[ \"$1\" = models ] || exit 9\nprintf 'Fetching\\nm-1\\tModel One\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, want := (Provider{}).Models(t.Context(), provider.ModelEnv{Binary: ok}), []provider.Model{{ID: "m-1", Label: "Model One"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
	bad := filepath.Join(dir, "agy-bad")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nprintf 'm-1\\tModel One\\n'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := (Provider{}).Models(t.Context(), provider.ModelEnv{Binary: bad}); got != nil {
		t.Fatalf("a failed run gave %+v", got)
	}
}
