package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/accounts/cswap"
	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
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

// ProviderAccount is one provider's signed-in account: what its files and
// transcripts show, and over that what its CLI answered when last asked.
type ProviderAccount struct {
	Email      string                 `json:"email,omitempty"`
	RateLimits *transcript.RateLimits `json:"rate_limits,omitempty"`
	SeenAt     time.Time              `json:"seen_at,omitempty"`
	// Limits are allowances that are not a five-hour and weekly pair.
	Limits []provider.AccountLimit `json:"limits,omitempty"`
	Plan   string                  `json:"plan,omitempty"`
	// Stats are figures without a bar, and Note says what the figures
	// cover or why there are none.
	Stats []provider.AccountStat `json:"stats,omitempty"`
	Note  string                 `json:"note,omitempty"`
	// Source says where the usage figures come from: SourceLive when the
	// provider's CLI was asked, SourceFiles when they are what it left on
	// disk. AsOf is when they were true.
	Source string    `json:"source,omitempty"`
	AsOf   time.Time `json:"as_of,omitzero"`
	// Refreshing is set while the CLI is being asked; an update follows.
	Refreshing bool `json:"refreshing,omitempty"`
	// LiveError is why the last attempt to ask failed.
	LiveError string `json:"live_error,omitempty"`
	// Org, Auth and Home are what the CLI itself says about the login:
	// the organisation, how it is signed in (provider.AuthSubscription, or
	// the CLI's word for a key) and which home directory this is about.
	// SignedOut is set when the home holds no login.
	Org       string `json:"org,omitempty"`
	Auth      string `json:"auth,omitempty"`
	Home      string `json:"home,omitempty"`
	SignedOut bool   `json:"signed_out,omitempty"`
	// QuotaFeed says where the status line feed stands for this login:
	// FeedOff, FeedWaiting or FeedOn. Empty when it does not apply.
	QuotaFeed string `json:"quota_feed,omitempty"`
}

// identEntry is what a provider's CLI last said about who is signed in
// under one home.
type identEntry struct {
	id provider.Identity
	at time.Time
}

// How identities are paced: how long an answer is kept, and how long the
// CLI may take to give one.
var (
	identTTL     = 10 * time.Minute
	identTimeout = 5 * time.Second
)

func identKey(prov, home string) string { return prov + "\x00" + filepath.Clean(home) }

// identity returns what is known about who is signed in under a home.
func (r *Registry) identity(prov, home string) (provider.Identity, bool) {
	if home == "" {
		return provider.Identity{}, false
	}
	r.acctMu.RLock()
	defer r.acctMu.RUnlock()
	e, ok := r.idents[identKey(prov, home)]
	return e.id, ok
}

// refreshIdentities asks the CLIs that can who is signed in under each home
// they are watched in, and puts the answers in the account view. An answer
// younger than identTTL is kept unless force is set. It runs CLIs, so it is
// for the background; it reports whether the view changed.
func (r *Registry) refreshIdentities(ctx context.Context, force bool) bool {
	type ask struct {
		p    provider.Provider
		ir   provider.IdentityReader
		home string
	}
	var cands, asks []ask
	for _, p := range r.provs {
		ir, ok := p.(provider.IdentityReader)
		if !ok || !r.Enabled(p.Name()) {
			continue
		}
		homes := []string{p.DefaultProfileDir()}
		for _, pr := range r.profilesOf(p.Name()) {
			homes = append(homes, pr.Dir)
		}
		seen := map[string]bool{}
		for _, h := range homes {
			if k := identKey(p.Name(), h); !seen[k] {
				seen[k] = true
				cands = append(cands, ask{p, ir, h})
			}
		}
	}
	now := time.Now()
	r.acctMu.RLock()
	for _, c := range cands {
		if e, had := r.idents[identKey(c.p.Name(), c.home)]; had && !force && now.Sub(e.at) < identTTL {
			continue
		}
		asks = append(asks, c)
	}
	r.acctMu.RUnlock()
	changed := false
	for _, a := range asks {
		// The CLI would create a home that is not there.
		if _, err := os.Stat(a.home); err != nil {
			continue
		}
		c, cancel := context.WithTimeout(ctx, identTimeout)
		id, err := a.ir.Identity(c, r.Binary(a.p), a.home)
		cancel()
		if err != nil {
			r.log.Debug("identity", "provider", a.p.Name(), "home", a.home, "err", err)
			continue
		}
		r.acctMu.Lock()
		k := identKey(a.p.Name(), a.home)
		if old, had := r.idents[k]; !had || old.id != id {
			changed = true
		}
		r.idents[k] = identEntry{id: id, at: time.Now()}
		r.acctMu.Unlock()
	}
	if !changed {
		return false
	}
	r.acctMu.Lock()
	r.applyIdentitiesLocked()
	r.acctMu.Unlock()
	return true
}

// applyIdentitiesLocked writes what the CLIs said about their default homes
// into the account view: a built-in provider's under Direct, an agent of
// the owner's under Providers like any other account. acctMu must be held.
func (r *Registry) applyIdentitiesLocked() {
	for _, p := range r.provs {
		if _, ok := p.(provider.IdentityReader); !ok {
			continue
		}
		home := p.DefaultProfileDir()
		e, ok := r.idents[identKey(p.Name(), home)]
		if !ok {
			continue
		}
		var a *ProviderAccount
		if provider.BaseOf(p) == "" {
			if r.accts.Direct == nil {
				r.accts.Direct = map[string]*ProviderAccount{}
			}
			if a = r.accts.Direct[p.Name()]; a == nil {
				a = &ProviderAccount{}
				r.accts.Direct[p.Name()] = a
			}
		} else {
			a = r.account(p.Name())
		}
		a.Email, a.Org, a.Plan, a.Auth, a.Home, a.SignedOut = e.id.Email, e.id.Org, e.id.Plan, e.id.Auth, home, !e.id.SignedIn
	}
}

// wantIdentity asks for the identities to be read again soon: a session
// runs under a home nothing is known about yet.
func (r *Registry) wantIdentity() {
	select {
	case r.identKick <- struct{}{}:
	default:
	}
}

// Where an account's usage figures come from.
const (
	SourceLive  = "live"
	SourceFiles = "files"
)

// How live usage is paced: how long a failed attempt is left alone, how
// soon a person pulling the page down may ask again, and how long one
// attempt may take.
var (
	liveFailWait  = 60 * time.Second
	liveForceWait = 30 * time.Second
	liveTimeout   = 40 * time.Second
)

// liveEntry is what a provider's CLI last said about an account's usage.
type liveEntry struct {
	account  string // the account it was asked about
	usage    provider.AccountUsage
	at       time.Time // when usage was obtained; zero before the first answer
	tried    time.Time // when the last attempt started
	err      string    // why the last attempt failed; "" when it did not
	hint     string    // why there is nothing to ask, for the person
	inflight bool
}

// overlayLive lays what the provider's CLI last answered over the figures
// from its files, in a copy that is about to be handed out. acctMu must be
// held.
func (r *Registry) overlayLive(name string, a *ProviderAccount) {
	if a.SignedOut && a.RateLimits == nil && len(a.Stats) == 0 {
		// A home that holds no login has no figures to be current or old.
		return
	}
	a.Source = SourceFiles
	if a.RateLimits != nil {
		a.AsOf = a.SeenAt
	}
	le := r.live[name]
	if le == nil || le.account != a.Email {
		return
	}
	a.Refreshing = le.inflight
	a.LiveError = le.err
	if le.hint != "" {
		// Nothing to ask here: the files' figures stand, with what would
		// change that.
		if a.Note != "" {
			a.Note += " "
		}
		a.Note += le.hint
	}
	if le.at.IsZero() {
		return
	}
	u := le.usage
	a.Source, a.AsOf = SourceLive, le.at
	if u.RateLimits != nil {
		// Limits a session reported after the answer are newer still.
		if a.RateLimits == nil || !a.SeenAt.After(le.at) {
			a.RateLimits, a.SeenAt = u.RateLimits, le.at
		} else {
			a.AsOf = a.SeenAt
		}
	}
	a.Limits, a.Plan = u.Limits, u.Plan
	if a.Plan == "" && a.RateLimits != nil {
		a.Plan = a.RateLimits.Plan
	}
	// The answer's figures first, then what the files add up.
	a.Stats = append(append([]provider.AccountStat(nil), u.Stats...), a.Stats...)
	a.Note = u.Note
}

// RefreshLiveUsage asks the CLIs of the providers that can for their
// accounts' current usage, in the background, and tells the listeners as
// each answers. It is for when a person looks at the account view: an
// answer younger than the configured time is kept, a failure is left alone
// for a minute, and force (the person pulled the page down) shortens the
// wait to half a minute. It reports whether anything was started.
func (r *Registry) RefreshLiveUsage(force bool) bool {
	if !r.cfg.Accounts.LiveOn() {
		return false
	}
	now := time.Now()
	ttl := r.cfg.Accounts.LiveTTL()
	type job struct {
		name string
		lr   provider.LiveUsageReader
		env  provider.LiveUsageEnv
	}
	var jobs []job
	for _, p := range r.provs {
		lr, ok := p.(provider.LiveUsageReader)
		if !ok || !r.Enabled(p.Name()) {
			continue
		}
		profs := r.profilesOf(p.Name())
		if len(profs) == 0 {
			continue
		}
		name := p.Name()
		r.acctMu.Lock()
		var held *ProviderAccount
		if name == legacyAccount {
			held = r.accts.Codex
		} else {
			held = r.accts.Providers[name]
		}
		if held == nil || held.Email == "" {
			// Nobody is signed in: nothing to ask about.
			r.acctMu.Unlock()
			continue
		}
		le := r.live[name]
		if le == nil || le.account != held.Email {
			le = &liveEntry{account: held.Email}
			r.live[name] = le
		}
		wait, floor := ttl, time.Duration(0)
		if pc, ok := p.(provider.LiveUsagePacer); ok {
			var keep time.Duration
			if keep, floor = pc.LiveUsagePace(); keep > wait {
				wait = keep
			}
		}
		if le.err != "" && liveFailWait < wait {
			wait = liveFailWait
		}
		if force && liveForceWait < wait {
			wait = liveForceWait
		}
		if wait < floor {
			wait = floor
		}
		if le.inflight || (!le.tried.IsZero() && now.Sub(le.tried) < wait) {
			r.acctMu.Unlock()
			continue
		}
		le.inflight, le.tried = true, now
		r.acctMu.Unlock()
		jobs = append(jobs, job{name, lr, provider.LiveUsageEnv{Binary: r.Binary(p), ProfileDir: profs[0].Dir, Account: held.Email, Term: r.usageTerm(), WorkDir: filepath.Join(config.StateDir(), "usage")}})
	}
	for _, j := range jobs {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
			defer cancel()
			started := time.Now()
			u, err := j.lr.LiveUsage(ctx, j.env)
			r.acctMu.Lock()
			le := r.live[j.name]
			if le == nil || le.account != j.env.Account {
				// The account changed meanwhile; this answer is about the old one.
				r.acctMu.Unlock()
				return
			}
			le.inflight = false
			switch {
			case err == nil:
				le.usage, le.at, le.err, le.hint = u, time.Now(), "", ""
			case errors.Is(err, provider.ErrNoLiveSource):
				le.err, le.hint = "", strings.TrimPrefix(err.Error(), provider.ErrNoLiveSource.Error()+": ")
			default:
				le.err, le.hint = err.Error(), ""
			}
			snap := r.snapshot()
			r.acctMu.Unlock()
			if err != nil {
				r.log.Info("live usage", "provider", j.name, "err", err, "took", time.Since(started).Round(time.Millisecond))
			} else {
				r.log.Info("live usage", "provider", j.name, "took", time.Since(started).Round(time.Millisecond))
			}
			r.each(func(l Listener) { l.AccountsUpdated(snap) })
		}()
	}
	return len(jobs) > 0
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
	snap.Usage = r.usage
	if snap.Codex != nil {
		cp := *snap.Codex
		r.overlayLive(legacyAccount, &cp)
		snap.Codex = &cp
	}
	if snap.Providers != nil {
		m := make(map[string]*ProviderAccount, len(snap.Providers))
		for k, v := range snap.Providers {
			cp := *v
			r.overlayLive(k, &cp)
			r.overlayQuota(k, &cp)
			m[k] = &cp
		}
		snap.Providers = m
	}
	if snap.Direct != nil {
		m := make(map[string]*ProviderAccount, len(snap.Direct))
		for k, v := range snap.Direct {
			cp := *v
			r.overlayQuota(k, &cp)
			m[k] = &cp
		}
		snap.Direct = m
	}
	return snap
}

// Accounts returns the latest account snapshot.
func (r *Registry) Accounts() AccountsSnapshot {
	r.acctMu.RLock()
	defer r.acctMu.RUnlock()
	return r.snapshot()
}

// accountFor names the account a session of prov under the home profile
// runs under. claude-swap knows which account its provider's default home
// is on. For any other home the CLI itself is asked, in the background: a
// session there is not signed in as whoever the default home is, and
// labelling it so would be wrong. Until the answer is in there is no name.
func (r *Registry) accountFor(prov, profile string, a AccountsSnapshot) string {
	defaultHome := true
	if p, ok := r.Provider(prov); ok && profile != "" {
		defaultHome = filepath.Clean(profile) == filepath.Clean(p.DefaultProfileDir())
	}
	if prov == cswapProvider && defaultHome {
		if cs, ok := a.Claude.(*cswap.Snapshot); ok && cs != nil && cs.Active != "" {
			return cs.Active
		}
	}
	if p, ok := r.Provider(prov); ok {
		if _, reads := p.(provider.IdentityReader); reads {
			id, known := r.identity(prov, firstNonEmpty(profile, p.DefaultProfileDir()))
			if !known {
				r.wantIdentity()
			}
			return id.Email
		}
	}
	if prov == cswapProvider {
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
		if rd.email == "" && u.RateLimits == nil && len(u.Stats) == 0 {
			// Nobody is signed in and nothing was used: no card to show,
			// for any provider. The page lists what was found on the
			// machine and nothing else.
			held := r.accts.Providers[rd.name] != nil
			if rd.name == legacyAccount {
				held = r.accts.Codex != nil
			}
			if !held {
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
	identities := func(force bool) {
		if r.refreshIdentities(ctx, force) {
			r.acctMu.RLock()
			snap := r.snapshot()
			r.acctMu.RUnlock()
			r.each(func(l Listener) { l.AccountsUpdated(snap) })
		}
	}
	refresh()
	identities(false)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
			identities(false)
		case <-r.identKick:
			// Let the scan that asked finish finding the homes first.
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			identities(false)
		case <-r.identForce:
			identities(true)
		}
	}
}

// RefreshAccounts triggers an out-of-band account refresh (a model switch
// hook, or someone asking for the account view). cswap itself rate-limits
// the network and the providers only read their own files here, so this is
// cheap; asking their CLIs is RefreshLiveUsage.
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
	if r.family(prov) == cswapProvider {
		r.RefreshAccounts(ctx)
	}
	// A session that starts or changes model may be on another login than
	// the last one seen: have the CLI asked again.
	if p, ok := r.Provider(prov); ok {
		if _, reads := p.(provider.IdentityReader); reads {
			select {
			case r.identForce <- struct{}{}:
			default:
			}
		}
	}
}

// usageTerm is the terminal a provider may start its own CLI in to read
// usage off its screen, or nil when the machine has none.
func (r *Registry) usageTerm() term.Backend {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := r.newSessionTerm(ctx, "")
	if err != nil {
		return nil
	}
	return b
}
