package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// The quota feed: what an agent's CLI told its status line command about
// the account's allowances, forwarded by `porthole statusline`. It is the
// source of five-hour and weekly figures for a login no account tool
// manages. The daemon is handed the figures; it reads no credential and
// asks no service for them.

// SourceStatusLine is ProviderAccount.Source for figures from the feed.
const SourceStatusLine = "statusline"

// Values of ProviderAccount.QuotaFeed.
const (
	FeedOff     = "off"     // the status line command is not installed in the home
	FeedWaiting = "waiting" // installed; no session has reported yet
	FeedOn      = "on"
)

// quotaKeep is how long figures are kept: a day past the longest window,
// after which nothing in them is still true.
const quotaKeep = 8 * 24 * time.Hour

// quotaEntry is the latest figures for one account.
type quotaEntry struct {
	// Family is the built-in provider the account is one of; Account the
	// login's name, or empty for a home nobody is signed in to, which is
	// then told apart by Home.
	Family     string                 `json:"family"`
	Account    string                 `json:"account,omitempty"`
	Home       string                 `json:"home,omitempty"`
	RateLimits *transcript.RateLimits `json:"rate_limits"`
	At         time.Time              `json:"at"`
}

func quotaKey(family, account, home string) string {
	if account != "" {
		return family + "\x00" + strings.ToLower(account)
	}
	return family + "\x00home:" + filepath.Clean(home)
}

// quotaState is the registry's share of the feed, guarded by acctMu except
// for installed, which has its own lock because it is read while a
// snapshot is made.
type quotaState struct {
	entries map[string]*quotaEntry
	path    string

	instMu    sync.Mutex
	installed map[string]instEntry
}

type instEntry struct {
	on bool
	at time.Time
}

// SetStateDir names the directory the registry keeps what must outlive a
// restart in, and loads what is there. Without it nothing is written,
// which is how tests run.
func (r *Registry) SetStateDir(dir string) {
	r.stateDir = dir
	r.openLedger(dir)
	path := filepath.Join(dir, "ledger", "quota.json")
	r.acctMu.Lock()
	defer r.acctMu.Unlock()
	r.quota.path = path
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var list []*quotaEntry
	if json.Unmarshal(b, &list) != nil {
		r.log.Warn("quota figures not read; starting without them", "file", path)
		return
	}
	now := time.Now()
	for _, e := range list {
		if e != nil && e.RateLimits != nil && now.Sub(e.At) < quotaKeep {
			r.quota.entries[quotaKey(e.Family, e.Account, e.Home)] = e
		}
	}
}

// StatusFeed takes what the status line command of one of owner's sessions
// was given. The figures belong to the login of the home the session runs
// from.
func (r *Registry) StatusFeed(owner provider.Provider, feed provider.StatusFeed) {
	if feed.RateLimits == nil {
		return
	}
	home := owner.DefaultProfileDir()
	for _, pr := range r.profilesOf(owner.Name()) {
		if feed.TranscriptPath != "" && strings.HasPrefix(feed.TranscriptPath, pr.Store+string(filepath.Separator)) {
			home = pr.Dir
			break
		}
	}
	id, known := r.identity(owner.Name(), home)
	if !known {
		// Figures for an account that cannot be named yet would be filed
		// under the home and never found again once the name is known.
		r.wantIdentity()
	}
	e := &quotaEntry{Family: provider.Family(owner), Account: id.Email, Home: home, RateLimits: feed.RateLimits, At: time.Now()}
	key := quotaKey(e.Family, e.Account, e.Home)
	r.acctMu.Lock()
	old := r.quota.entries[key]
	same := old != nil && reflect.DeepEqual(old.RateLimits, e.RateLimits)
	r.quota.entries[key] = e
	var snap AccountsSnapshot
	if !same {
		r.saveQuotaLocked()
		snap = r.snapshot()
	}
	r.acctMu.Unlock()
	if !same {
		r.each(func(l Listener) { l.AccountsUpdated(snap) })
	}
}

// saveQuotaLocked writes the figures. acctMu must be held.
func (r *Registry) saveQuotaLocked() {
	if r.quota.path == "" {
		return
	}
	list := make([]*quotaEntry, 0, len(r.quota.entries))
	now := time.Now()
	for k, e := range r.quota.entries {
		if now.Sub(e.At) >= quotaKeep {
			delete(r.quota.entries, k)
			continue
		}
		list = append(list, e)
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(r.quota.path), 0o700); err != nil {
		r.log.Debug("quota figures not saved", "err", err)
		return
	}
	tmp := r.quota.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err == nil {
		err = os.Rename(tmp, r.quota.path)
		if err != nil {
			r.log.Debug("quota figures not saved", "err", err)
		}
	}
}

// overlayQuota lays the feed's figures over an account that is about to be
// handed out, and says where the feed stands for it. name is the provider
// the entry is for. acctMu must be held.
func (r *Registry) overlayQuota(name string, a *ProviderAccount) {
	p, ok := r.Provider(name)
	if !ok {
		return
	}
	sl, ok := p.(provider.StatusLine)
	// Only a login to a plan has allowances that renew; a key is billed by
	// use and the CLI gives its status line nothing to forward.
	if !ok || a.SignedOut || a.Home == "" || a.Auth != provider.AuthSubscription {
		return
	}
	e := r.quota.entries[quotaKey(provider.Family(p), a.Email, a.Home)]
	if e != nil && time.Since(e.At) < quotaKeep && e.RateLimits != nil {
		rl := *e.RateLimits
		if a.Plan != "" {
			rl.Plan = a.Plan
		}
		a.RateLimits, a.SeenAt, a.AsOf, a.Source, a.QuotaFeed = &rl, e.At, e.At, SourceStatusLine, FeedOn
		return
	}
	if r.statusLineInstalled(sl, a.Home) {
		a.QuotaFeed = FeedWaiting
	} else {
		a.QuotaFeed = FeedOff
	}
}

// statusLineInstalled reports whether the status line command is in a
// home's settings, read at most twice a minute: a snapshot is made on every
// scan.
func (r *Registry) statusLineInstalled(sl provider.StatusLine, home string) bool {
	r.quota.instMu.Lock()
	defer r.quota.instMu.Unlock()
	if e, ok := r.quota.installed[home]; ok && time.Since(e.at) < 30*time.Second {
		return e.on
	}
	on := sl.StatusLineInstalled(home)
	r.quota.installed[home] = instEntry{on: on, at: time.Now()}
	return on
}
