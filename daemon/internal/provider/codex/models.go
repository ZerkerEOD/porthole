package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// efforts are the values of model_reasoning_effort most models take. A
// model with a different set lists its own.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// effortRe is what an effort looks like. The set differs by model and
// grows with the CLI, so the value is checked for shape, and the CLI
// refuses one its model does not take.
var effortRe = regexp.MustCompile(`^[a-z]{2,12}$`)

var _ provider.ModelLister = Provider{}

// modelsCacheFile is where the CLI keeps the model list it last fetched.
const modelsCacheFile = "models_cache.json"

// maxModelsFile bounds how much of the cache is read.
const maxModelsFile = 4 << 20

// Models reads the CLI's own cache of the models the signed-in account can
// use, in the order its picker shows them. Before the CLI has written one,
// the models of recent sessions stand in.
func (Provider) Models(_ context.Context, env provider.ModelEnv) []provider.Model {
	if out := cachedModels(filepath.Join(env.ProfileDir, modelsCacheFile)); len(out) > 0 {
		return out
	}
	return provider.SeenModels(env.Seen, 6, nil)
}

func cachedModels(path string) []provider.Model {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxModelsFile {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Models []struct {
			Slug       string `json:"slug"`
			Name       string `json:"display_name"`
			Visibility string `json:"visibility"`
			Priority   int    `json:"priority"`
			Levels     []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	ms := doc.Models
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Priority < ms[j].Priority })
	var out []provider.Model
	for _, m := range ms {
		if m.Visibility != "list" || !provider.SafeArg(m.Slug) {
			continue
		}
		model := provider.Model{ID: m.Slug, Label: m.Name}
		for _, l := range m.Levels {
			if effortRe.MatchString(l.Effort) {
				model.Efforts = append(model.Efforts, l.Effort)
			}
		}
		out = append(out, model)
	}
	return out
}
