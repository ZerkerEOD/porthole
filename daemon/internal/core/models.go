package core

import (
	"context"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// modelsEvery is how often the model lists are read again. A list changes
// when a CLI is updated or an account's plan does, so this is slow.
const modelsEvery = 6 * time.Hour

// maxModels bounds a list sent to the app, and for an agent that fronts
// several services what one service may take of it, so that a service with
// a long list does not push the others out. maxModelsInAll bounds such an
// agent's whole list.
const (
	maxModels      = 60
	maxModelsInAll = 4 * maxModels
)

// Models returns the models the app offers when starting a session of a
// provider: the list from the configuration when there is one, otherwise
// what the provider last reported. Empty when neither says anything.
func (r *Registry) Models(name string) []provider.Model {
	if conf := r.cfg.Provider(name).Models; len(conf) > 0 {
		out := []provider.Model{}
		p, known := r.Provider(name)
		for _, id := range conf {
			if (known && provider.ValidModel(p, id)) || (!known && provider.SafeArg(id)) {
				out = append(out, provider.Model{ID: id})
			}
		}
		return out
	}
	r.modelMu.RLock()
	defer r.modelMu.RUnlock()
	return append([]provider.Model(nil), r.models[name]...)
}

// effortKnown reports whether a session of p on model may be started with
// effort: the provider lists it, or the model does for itself.
func (r *Registry) effortKnown(p provider.Provider, model, effort string) bool {
	if provider.HasEffort(p.Caps().Efforts, effort) {
		return true
	}
	for _, m := range r.Models(p.Name()) {
		if (model == "" || m.ID == model) && provider.HasEffort(m.Efforts, effort) {
			return true
		}
	}
	return false
}

// seenModels lists the models of a provider's sessions, most recent first.
func (r *Registry) seenModels(name string) []string {
	var out []string
	for _, s := range r.Sessions() {
		if s.Provider == name && s.Model != "" {
			out = append(out, s.Model)
		}
	}
	return out
}

// RefreshModels asks every enabled provider that can list its models, and
// keeps the answers. A provider may run its CLI for this, so it happens
// off the scan loop.
func (r *Registry) RefreshModels(ctx context.Context) {
	for _, p := range r.enabledProviders() {
		ml, ok := p.(provider.ModelLister)
		if !ok {
			continue
		}
		dir := p.DefaultProfileDir()
		if ps := r.profilesOf(p.Name()); len(ps) > 0 {
			dir = ps[0].Dir
		}
		var list []provider.Model
		have := map[string]bool{}
		inGroup := map[string]int{}
		for _, m := range ml.Models(ctx, provider.ModelEnv{Binary: r.Binary(p), ProfileDir: dir, Seen: r.seenModels(p.Name())}) {
			if len(list) >= maxModelsInAll {
				break
			}
			if have[m.ID] || !provider.ValidModel(p, m.ID) || inGroup[m.Group] >= maxModels {
				continue
			}
			have[m.ID] = true
			inGroup[m.Group]++
			list = append(list, m)
		}
		if ctx.Err() != nil {
			return
		}
		r.modelMu.Lock()
		// A list that came back empty (the CLI was offline, say) does not
		// erase one read earlier.
		if len(list) > 0 || r.models[p.Name()] == nil {
			r.models[p.Name()] = list
		}
		r.modelMu.Unlock()
		r.log.Debug("models", "provider", p.Name(), "count", len(list))
	}
}

// modelsSoonEvery is the least time between two readings asked for by
// kickModels.
const modelsSoonEvery = 2 * time.Minute

// kickModels reads the model lists again soon, for a provider whose list
// comes from its running sessions: the first session to appear is the first
// chance to ask.
func (r *Registry) kickModels() {
	r.modelMu.Lock()
	due := time.Since(r.modelsKicked) >= modelsSoonEvery
	if due {
		r.modelsKicked = time.Now()
	}
	r.modelMu.Unlock()
	if !due {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		r.RefreshModels(ctx)
		r.each(func(l Listener) { l.ModelsUpdated() })
	}()
}

func (r *Registry) modelsLoop(ctx context.Context) {
	r.RefreshModels(ctx)
	t := time.NewTicker(modelsEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.RefreshModels(ctx)
		}
	}
}
