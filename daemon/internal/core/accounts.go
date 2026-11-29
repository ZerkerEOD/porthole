package core

import (
	"context"
	"reflect"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/accounts/cswap"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// The account view predates the provider layer, and the app reads two fixed
// keys from it: "claude" (the claude-swap document, when cswap is installed)
// and "codex". They stay as they are on the wire. Every other provider's
// account goes under "providers", keyed by provider name. This file is the
// one place in core that names a provider.
const (
	cswapProvider = "claude" // the provider whose accounts claude-swap manages
	legacyAccount = "codex"  // the provider whose account has its own wire key
)

// ProviderAccount is one provider's signed-in account as far as local files
// and transcripts show it.
type ProviderAccount struct {
	Email      string                 `json:"email,omitempty"`
	RateLimits *transcript.RateLimits `json:"rate_limits,omitempty"`
	SeenAt     time.Time              `json:"seen_at,omitempty"`
	// Stats are figures the provider adds up from its own files, and Note
	// says what they cover or why there are none.
	Stats []provider.AccountStat `json:"stats,omitempty"`
	Note  string                 `json:"note,omitempty"`
}

// account returns the entry for a provider, creating it. acctMu must be held.
func (r *Registry) account(name string) *ProviderAccount {
	if name == legacyAccount {
		if r.accts.Codex == nil {
			r.accts.Codex = &Codex{}
		}
		return r.accts.Codex
	}
	if r.accts.Providers == nil {
		r.accts.Providers = map[string]*ProviderAccount{}
	}
	a := r.accts.Providers[name]
	if a == nil {
		a = &ProviderAccount{}
		r.accts.Providers[name] = a
	}
	return a
}

// snapshot copies the account view so a listener never shares the entries
// the registry keeps updating. acctMu must be held.
func (r *Registry) snapshot() AccountsSnapshot {
	snap := r.accts
	if snap.Codex != nil {
		cp := *snap.Codex
		snap.Codex = &cp
	}
	if snap.Providers != nil {
		m := make(map[string]*ProviderAccount, len(snap.Providers))
		for k, v := range snap.Providers {
			cp := *v
			m[k] = &cp
		}
		snap.Providers = m
	}
	return snap
}

// Accounts returns the latest account snapshot.
func (r *Registry) Accounts() AccountsSnapshot {
	r.acctMu.RLock()
	defer r.acctMu.RUnlock()
	return r.snapshot()
}

// accountFor names the account a session of prov runs under.
func (r *Registry) accountFor(prov string, a AccountsSnapshot) string {
	if prov == cswapProvider {
		if cs, ok := a.Claude.(*cswap.Snapshot); ok && cs != nil {
			return cs.Active
		}
		return ""
	}
	if prov == legacyAccount {
		if a.Codex != nil {
			return a.Codex.Email
		}
		return ""
	}
	if pa := a.Providers[prov]; pa != nil {
		return pa.Email
	}
	return ""
}

// setRateLimits records the rate limits a provider's transcript reported,
// unless a newer report is already held.
func (r *Registry) setRateLimits(prov string, rl *transcript.RateLimits, at time.Time) {
	r.acctMu.Lock()
	a := r.account(prov)
	if at.IsZero() {
		at = time.Now()
	}
	if a.SeenAt.After(at) {
		r.acctMu.Unlock()
		return
	}
	a.RateLimits, a.SeenAt = rl, at
	snap := r.snapshot()
	r.acctMu.Unlock()
	r.each(func(l Listener) { l.AccountsUpdated(snap) })
}

// providerRead is what one provider's files say about its account.
type providerRead struct {
	name     string
	email    string
	usage    provider.AccountUsage
	hasUsage bool
}

// readProviderAccounts asks every enabled provider that can for its account
// and usage. It reads files, so it runs without the account lock.
func (r *Registry) readProviderAccounts(now time.Time) []providerRead {
	var out []providerRead
	for _, p := range r.provs {
		ar, hasAccount := p.(provider.AccountReader)
		ur, hasUsage := p.(provider.UsageReader)
		if (!hasAccount && !hasUsage) || !r.Enabled(p.Name()) {
			continue
		}
		profs := r.profilesOf(p.Name())
		if len(profs) == 0 {
			continue
		}
		rd := providerRead{name: p.Name(), hasUsage: hasUsage}
		if hasAccount {
			rd.email = ar.AccountEmail(profs[0].Dir)
		}
		if hasUsage {
			rd.usage = ur.AccountUsage(profs[0].Dir, now)
		}
		out = append(out, rd)
	}
	return out
}

// applyProviderAccountsLocked records what readProviderAccounts found and
// reports whether anything changed. Rate limits a session reported later
// than the files' are kept. acctMu must be held.
func (r *Registry) applyProviderAccountsLocked(reads []providerRead) bool {
	changed := false
	for _, rd := range reads {
		u := rd.usage
		if rd.email == "" && u.RateLimits == nil && len(u.Stats) == 0 && rd.name != legacyAccount {
			// Nobody is signed in and nothing was used: no card to show.
			if _, held := r.accts.Providers[rd.name]; !held {
				continue
			}
		}
		a := r.account(rd.name)
		if rd.email != "" && rd.email != a.Email {
			a.Email, changed = rd.email, true
		}
		if !rd.hasUsage {
			continue
		}
		if u.RateLimits != nil && u.SeenAt.After(a.SeenAt) {
			a.RateLimits, a.SeenAt, changed = u.RateLimits, u.SeenAt, true
		}
		if a.Note != u.Note || !reflect.DeepEqual(a.Stats, u.Stats) {
			a.Stats, a.Note, changed = u.Stats, u.Note, true
		}
	}
	return changed
}

func (r *Registry) accountsLoop(ctx context.Context) {
	interval := time.Duration(r.cfg.Cswap.PollIntervalS) * time.Second
	if interval < 60*time.Second {
		interval = 60 * time.Second
	}
	refresh := func() {
		changed := false
		reads := r.readProviderAccounts(time.Now())
		r.acctMu.Lock()
		if r.cfg.Cswap.On() && r.cs.Available() {
			if snap, err := r.cs.List(ctx); err == nil {
				r.accts.Claude = snap
				changed = true
			} else {
				r.log.Debug("cswap list", "err", err)
			}
		}
		if r.applyProviderAccountsLocked(reads) {
			changed = true
		}
		r.accts.FetchedAt = time.Now()
		snap := r.snapshot()
		r.acctMu.Unlock()
		if changed {
			r.each(func(l Listener) { l.AccountsUpdated(snap) })
		}
	}
	refresh()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
		}
	}
}

// RefreshAccounts triggers an out-of-band account refresh (a model switch
// hook, or someone asking for the account view). cswap itself rate-limits
// the network and the providers only read their own files, so this is cheap.
func (r *Registry) RefreshAccounts(ctx context.Context) {
	var claude any
	if r.cfg.Cswap.On() && r.cs.Available() {
		if snap, err := r.cs.List(ctx); err == nil {
			claude = snap
		}
	}
	reads := r.readProviderAccounts(time.Now())
	r.acctMu.Lock()
	r.applyProviderAccountsLocked(reads)
	if claude != nil {
		r.accts.Claude = claude
	}
	r.accts.FetchedAt = time.Now()
	cp := r.snapshot()
	r.acctMu.Unlock()
	r.each(func(l Listener) { l.AccountsUpdated(cp) })
}

// RefreshAccountsFor refreshes the account view after a session of prov
// started or switched model, when an account tool serves that provider.
func (r *Registry) RefreshAccountsFor(ctx context.Context, prov string) {
	if prov == cswapProvider {
		r.RefreshAccounts(ctx)
	}
}
