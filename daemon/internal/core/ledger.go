package core

import (
	"context"
	"path/filepath"
	"reflect"
	"sort"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/ledger"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// UsageSnapshot is how many tokens each agent's sessions used, from the
// ledger the daemon keeps of the agents' own session files. It needs no
// account: an agent the owner points at a server of their own is counted
// like any other.
type UsageSnapshot struct {
	// TZ names the time zone days are cut in, and Today is the date there.
	TZ    string `json:"tz"`
	Today string `json:"today"`
	// Backfilling is set while the session files from before the ledger
	// existed are still being read: the figures are not complete yet.
	Backfilling bool `json:"backfilling,omitempty"`
	// Agents is keyed by provider name.
	Agents map[string]*AgentUsage `json:"agents,omitempty"`
}

// UsageWindows are the counts of today, of the last 7 days and of the last
// 30, each including today.
type UsageWindows struct {
	Today ledger.Counts `json:"today"`
	D7    ledger.Counts `json:"d7"`
	D30   ledger.Counts `json:"d30"`
}

// AgentUsage is one agent's use: in all, and by model, the most used first.
type AgentUsage struct {
	UsageWindows
	Models []ModelUsage `json:"models,omitempty"`
	// Cost is what the tokens come to at the prices in the agent's
	// configuration, when it has any. It is an estimate: the server's
	// bill is its own.
	Cost *UsageCost `json:"cost,omitempty"`
}

// ModelUsage is the use of one model by one agent.
type ModelUsage struct {
	Model string `json:"model"`
	// Group and Label are set for an agent that fronts several services:
	// the service that ran the model, and the model's name within it.
	Group string `json:"group,omitempty"`
	Label string `json:"label,omitempty"`
	UsageWindows
}

// UsageCost is a cost per window: an estimate, in the currency of the
// prices the owner configured, or what the agent itself recorded.
type UsageCost struct {
	Today float64 `json:"today"`
	D7    float64 `json:"d7"`
	D30   float64 `json:"d30"`
	// Source is "recorded" when the figures are the agent's own record of
	// what its replies cost, and empty for an estimate.
	Source string `json:"source,omitempty"`
}

// CostRecorded is UsageCost.Source for figures the agent recorded itself.
const CostRecorded = "recorded"

// How the ledger is fed: how often the session files are looked at, how
// far back a file must have changed to be read at all, and how long after
// the start the first reading waits for the first scan to find the homes.
var (
	ledgerEvery = time.Minute
	ledgerSince = 45 * 24 * time.Hour
	ledgerFirst = 5 * time.Second
)

// ledgerLoop feeds the ledger from the agents' session files until ctx
// ends, and saves it then.
func (r *Registry) ledgerLoop(ctx context.Context) {
	if r.ledger == nil {
		return
	}
	defer func() {
		if err := r.ledger.Save(); err != nil {
			r.log.Warn("usage ledger not saved", "err", err)
		}
	}()
	select {
	case <-ctx.Done():
		return
	case <-time.After(ledgerFirst):
	}
	r.setUsage(true)
	r.ledgerPass(ctx)
	r.setUsage(false)
	t := time.NewTicker(ledgerEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.ledgerPass(ctx)
			r.setUsage(false)
		}
	}
}

// usageStores maps each store that has an owner now to the agent that owns
// it. Rows are kept by store, so an agent defined, renamed or removed later
// still gets, or gives up, the right history.
func (r *Registry) usageStores() map[string]string {
	out := map[string]string{}
	for _, p := range r.provs {
		if _, ok := p.(provider.UsageScanner); !ok || !r.Enabled(p.Name()) {
			continue
		}
		for _, pr := range r.profilesOf(p.Name()) {
			if _, taken := out[pr.Store]; !taken {
				out[pr.Store] = p.Name()
			}
		}
	}
	return out
}

// ledgerPass reads what is new in every session file that changed.
func (r *Registry) ledgerPass(ctx context.Context) {
	since := time.Now().Add(-ledgerSince)
	for store, name := range r.usageStores() {
		p, _ := r.Provider(name)
		us := p.(provider.UsageScanner)
		for _, f := range us.UsageFiles(store, since) {
			if ctx.Err() != nil {
				return
			}
			off, changed := r.ledger.Cursor(f.Path, f.Size, f.ModTime)
			if !changed {
				continue
			}
			for {
				replies, next, err := us.ScanUsage(f.Path, off)
				if err != nil {
					r.log.Debug("usage scan", "file", f.Path, "err", err)
					break
				}
				r.ledger.Apply(store, f.Path, replies, next, f.Size, f.ModTime)
				if next <= off || next >= f.Size || ctx.Err() != nil {
					break
				}
				off = next
			}
		}
		// A long first reading is saved as it goes, so a restart in the
		// middle of it does not start it over.
		if r.ledger.Dirty() {
			if err := r.ledger.Save(); err != nil {
				r.log.Warn("usage ledger not saved", "err", err)
			}
		}
	}
}

// setUsage rebuilds the usage part of the account view from the ledger and
// tells the listeners when it changed.
func (r *Registry) setUsage(backfilling bool) {
	snap := r.buildUsage(backfilling)
	r.acctMu.Lock()
	same := reflect.DeepEqual(r.usage, snap)
	r.usage = snap
	var view AccountsSnapshot
	if !same {
		view = r.snapshot()
	}
	r.acctMu.Unlock()
	if !same {
		r.each(func(l Listener) { l.AccountsUpdated(view) })
	}
}

// dayBefore returns the date n days before day (2006-01-02).
func dayBefore(day string, n int) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, -n).Format("2006-01-02")
}

func (r *Registry) buildUsage(backfilling bool) *UsageSnapshot {
	today := r.ledger.Today()
	snap := &UsageSnapshot{TZ: r.ledger.Zone(), Today: today, Backfilling: backfilling, Agents: map[string]*AgentUsage{}}
	from7, from30 := dayBefore(today, 6), dayBefore(today, 29)
	stores := r.usageStores()
	byModel := map[string]map[string]*ModelUsage{}
	for _, row := range r.ledger.Rows() {
		name, ok := stores[row.Store]
		if !ok || row.Day < from30 || row.Day > today {
			continue
		}
		models := byModel[name]
		if models == nil {
			models = map[string]*ModelUsage{}
			byModel[name] = models
		}
		m := models[row.Model]
		if m == nil {
			m = &ModelUsage{Model: row.Model}
			models[row.Model] = m
		}
		m.D30.Add(row.Counts)
		if row.Day >= from7 {
			m.D7.Add(row.Counts)
		}
		if row.Day == today {
			m.Today.Add(row.Counts)
		}
	}
	// An agent of the owner's has an entry even when it was not used: the
	// owner defined it, and the app says "no use" under its name. A built-in
	// agent that was not used has none, so a CLI that is merely installed
	// gets no section.
	for _, name := range stores {
		if len(byModel[name]) == 0 && r.family(name) == name {
			continue
		}
		a := &AgentUsage{}
		grouper, _ := r.providerNamed(name).(provider.ModelGrouper)
		for _, m := range byModel[name] {
			if grouper != nil {
				m.Group, m.Label = grouper.ModelGroup(m.Model)
			}
			a.Models = append(a.Models, *m)
			a.Today.Add(m.Today)
			a.D7.Add(m.D7)
			a.D30.Add(m.D30)
		}
		sort.Slice(a.Models, func(i, j int) bool {
			if ti, tj := a.Models[i].D30.Tokens(), a.Models[j].D30.Tokens(); ti != tj {
				return ti > tj
			}
			return a.Models[i].Model < a.Models[j].Model
		})
		if ac, ok := r.cfg.Agent(name); ok && ac.Priced() {
			price := func(v *float64, fallback float64) float64 {
				if v != nil {
					return *v
				}
				return fallback
			}
			in, out := price(ac.PriceIn, 0), price(ac.PriceOut, 0)
			read, write := price(ac.PriceCacheRead, in), price(ac.PriceCacheWrite, in)
			cost := func(c ledger.Counts) float64 {
				return (float64(c.Input)*in + float64(c.Output)*out + float64(c.CacheRead)*read + float64(c.CacheWrite)*write) / 1e6
			}
			a.Cost = &UsageCost{Today: cost(a.Today), D7: cost(a.D7), D30: cost(a.D30)}
		} else if a.D30.Cost > 0 {
			// The agent keeps its own account of what its replies cost.
			a.Cost = &UsageCost{Today: a.Today.Cost, D7: a.D7.Cost, D30: a.D30.Cost, Source: CostRecorded}
		}
		snap.Agents[name] = a
	}
	return snap
}

// providerNamed returns the provider called name, or nil.
func (r *Registry) providerNamed(name string) provider.Provider {
	p, _ := r.Provider(name)
	return p
}

// Flush writes what is kept across restarts and has not been written yet.
// The daemon calls it as it stops.
func (r *Registry) Flush() {
	if r.ledger == nil {
		return
	}
	if err := r.ledger.Save(); err != nil {
		r.log.Warn("usage ledger not saved", "err", err)
	}
}

// openLedger starts the ledger under the state directory.
func (r *Registry) openLedger(dir string) {
	l, err := ledger.Open(filepath.Join(dir, "ledger"))
	if err != nil {
		r.log.Warn("usage ledger", "err", err)
	}
	r.ledger = l
}
