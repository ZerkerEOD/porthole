package core

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

// listingFake is a provider that lists models.
type listingFake struct {
	*providertest.Fake
	list func(env provider.ModelEnv) []provider.Model
}

func (l listingFake) Models(_ context.Context, env provider.ModelEnv) []provider.Model {
	return l.list(env)
}

func TestModelsAreReadOnceAndKept(t *testing.T) {
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true, Efforts: []string{"low", "high"}}}
	answer := []provider.Model{{ID: "m-1", Label: "One"}, {ID: "m-1"}, {ID: "--bad"}, {ID: "m-2", Efforts: []string{"ultra"}}}
	var env provider.ModelEnv
	p := listingFake{f, func(e provider.ModelEnv) []provider.Model { env = e; return answer }}
	cfg := config.Default()
	r := NewWith(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), []provider.Provider{p})
	if got := r.Models("fake"); len(got) != 0 {
		t.Fatalf("models before a read = %+v", got)
	}
	r.upsert(Session{Key: "fake:s1", ID: "s1", Provider: "fake", Model: "seen-model"})
	r.RefreshModels(t.Context())
	want := []provider.Model{{ID: "m-1", Label: "One"}, {ID: "m-2", Efforts: []string{"ultra"}}}
	if got := r.Models("fake"); !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
	if env.Binary != "fake" || env.ProfileDir != f.Home || !reflect.DeepEqual(env.Seen, []string{"seen-model"}) {
		t.Fatalf("env = %+v", env)
	}
	// An empty answer later (the CLI was offline) keeps the earlier list.
	answer = nil
	r.RefreshModels(t.Context())
	if got := r.Models("fake"); !reflect.DeepEqual(got, want) {
		t.Fatalf("models after an empty read = %+v", got)
	}

	// An effort is accepted when the provider lists it, or the chosen
	// model does.
	for _, c := range []struct {
		model, effort string
		want          bool
	}{{"", "low", true}, {"m-1", "high", true}, {"m-2", "ultra", true}, {"m-1", "ultra", false}, {"", "ultra", true}, {"", "max", false}} {
		if got := r.effortKnown(p, c.model, c.effort); got != c.want {
			t.Errorf("effortKnown(%q, %q) = %v, want %v", c.model, c.effort, got, c.want)
		}
	}
}

func TestConfiguredModelsReplaceTheList(t *testing.T) {
	cfg := config.Default()
	cfg.Claude.Models = []string{"opus[1m]", "--nope", "claude-fable-5-2"}
	r := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.models["claude"] = []provider.Model{{ID: "fable"}}
	if got, want := r.Models("claude"), []provider.Model{{ID: "opus[1m]"}, {ID: "claude-fable-5-2"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
}
