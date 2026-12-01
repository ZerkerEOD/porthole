package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// liveFake is a provider whose CLI can be asked for current usage.
type liveFake struct {
	*acctFake
	mu    sync.Mutex
	calls int
	envs  []provider.LiveUsageEnv
	// answer is what the next call returns; gate, when set, holds a call
	// until it is closed.
	answer func() (provider.AccountUsage, error)
	gate   chan struct{}
}

func (l *liveFake) LiveUsage(_ context.Context, env provider.LiveUsageEnv) (provider.AccountUsage, error) {
	l.mu.Lock()
	l.calls++
	l.envs = append(l.envs, env)
	answer, gate := l.answer, l.gate
	l.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return answer()
}

func (l *liveFake) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

func (l *liveFake) set(answer func() (provider.AccountUsage, error)) {
	l.mu.Lock()
	l.answer = answer
	l.mu.Unlock()
}

// updates counts the account views pushed to listeners.
type updates struct {
	listenerFuncs
	ch chan AccountsSnapshot
}

func (u updates) AccountsUpdated(s AccountsSnapshot) { u.ch <- s }

type liveEnv struct {
	t   *testing.T
	r   *Registry
	f   *liveFake
	upd chan AccountsSnapshot
}

func newLiveEnv(t *testing.T, base provider.AccountUsage) *liveEnv {
	t.Helper()
	f := &liveFake{acctFake: &acctFake{Fake: &providertest.Fake{ID: "agent", Home: t.TempDir()}, email: "me@example.com", usage: base}}
	if err := os.MkdirAll(f.Store(), 0o755); err != nil {
		t.Fatal(err)
	}
	r, _ := fakeRegistry(t, f)
	r.discoverProfiles(nil)
	r.acctMu.Lock()
	r.applyProviderAccountsLocked(r.readProviderAccounts(time.Now()))
	r.acctMu.Unlock()
	e := &liveEnv{t: t, r: r, f: f, upd: make(chan AccountsSnapshot, 16)}
	r.AddListener(updates{ch: e.upd})
	return e
}

// card waits for the next pushed account view and returns the agent's card.
func (e *liveEnv) card() *ProviderAccount {
	e.t.Helper()
	select {
	case s := <-e.upd:
		return s.Providers["agent"]
	case <-time.After(5 * time.Second):
		e.t.Fatal("no account update")
		return nil
	}
}

func (e *liveEnv) now() *ProviderAccount { return e.r.Accounts().Providers["agent"] }

// since moves the last attempt back, as if that much time had passed.
func (e *liveEnv) since(d time.Duration) {
	e.r.acctMu.Lock()
	e.r.live["agent"].tried = time.Now().Add(-d)
	e.r.acctMu.Unlock()
}

func fresh(pct float64) func() (provider.AccountUsage, error) {
	return func() (provider.AccountUsage, error) {
		return provider.AccountUsage{
			RateLimits: &transcript.RateLimits{Plan: "plus", Primary: &transcript.RateWindow{UsedPercent: pct, WindowMinutes: 300}},
			Limits:     []provider.AccountLimit{{Label: "Chat", UsedPercent: 25, Detail: "150 of 200 left"}},
			Stats:      []provider.AccountStat{{Label: "Limit resets", Value: "3"}},
			Note:       "from the service",
		}, nil
	}
}

func TestLiveUsageIsAskedForOnceAndKept(t *testing.T) {
	old := time.Date(2026, 5, 8, 10, 54, 0, 0, time.UTC)
	e := newLiveEnv(t, provider.AccountUsage{
		RateLimits: &transcript.RateLimits{Primary: &transcript.RateWindow{UsedPercent: 1, WindowMinutes: 300}}, SeenAt: old,
		Stats: []provider.AccountStat{{Label: "Local", Value: "7"}}, Note: "from the files",
	})
	// Before anyone looks: the files' figures, said to be the files'.
	if c := e.now(); c.Source != SourceFiles || !c.AsOf.Equal(old) || c.RateLimits.Primary.UsedPercent != 1 || c.Refreshing || c.Note != "from the files" {
		t.Fatalf("before: %+v", c)
	}
	if e.f.count() != 0 {
		t.Fatal("the CLI was asked before anyone looked")
	}

	e.f.gate = make(chan struct{})
	e.f.set(fresh(31))
	if !e.r.RefreshLiveUsage(false) {
		t.Fatal("nothing started")
	}
	// The view answers at once with what is held, and says more is coming.
	if c := e.now(); !c.Refreshing || c.Source != SourceFiles || c.RateLimits.Primary.UsedPercent != 1 {
		t.Fatalf("while asking: %+v", c)
	}
	// A second look meanwhile does not ask again.
	if e.r.RefreshLiveUsage(true) {
		t.Fatal("asked twice at once")
	}
	close(e.f.gate)
	c := e.card()
	if c.Source != SourceLive || c.Refreshing || c.LiveError != "" || c.RateLimits.Primary.UsedPercent != 31 || c.Plan != "plus" || time.Since(c.AsOf) > time.Minute || !c.SeenAt.Equal(c.AsOf) {
		t.Fatalf("after the answer: %+v", c)
	}
	if len(c.Limits) != 1 || c.Limits[0].Label != "Chat" || c.Note != "from the service" {
		t.Fatalf("limits and note: %+v", c)
	}
	// The answer's figures come first, the files' after.
	if len(c.Stats) != 2 || c.Stats[0].Label != "Limit resets" || c.Stats[1].Label != "Local" {
		t.Fatalf("stats: %+v", c.Stats)
	}
	if env := e.f.envs[0]; env.Account != "me@example.com" || env.Binary != "agent" || env.ProfileDir != e.f.Home {
		t.Fatalf("env = %+v", env)
	}
	b, _ := json.Marshal(c)
	for _, want := range []string{`"source":"live"`, `"as_of":"`, `"limits":[{"label":"Chat","used_percent":25,"detail":"150 of 200 left"}]`, `"plan":"plus"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("json lacks %s: %s", want, b)
		}
	}
	if strings.Contains(string(b), "refreshing") || strings.Contains(string(b), "live_error") {
		t.Errorf("json carries an empty field: %s", b)
	}

	// Kept: looking again inside the time asks nobody, pulled down or not.
	e.f.gate = nil
	for _, force := range []bool{false, true} {
		if e.r.RefreshLiveUsage(force) || e.f.count() != 1 {
			t.Fatalf("asked again too soon (force=%v, calls=%d)", force, e.f.count())
		}
	}
	// Pulling the page down after half a minute asks; just opening it does not.
	e.since(liveForceWait + time.Second)
	if e.r.RefreshLiveUsage(false) {
		t.Fatal("asked again inside the time without being pulled")
	}
	e.f.set(fresh(40))
	if !e.r.RefreshLiveUsage(true) {
		t.Fatal("a pull after half a minute did not ask")
	}
	if c := e.card(); c.RateLimits.Primary.UsedPercent != 40 {
		t.Fatalf("after the pull: %+v", c)
	}
	// Past the time, opening the page asks.
	e.since(e.r.cfg.Accounts.LiveTTL() + time.Second)
	e.f.set(fresh(55))
	if !e.r.RefreshLiveUsage(false) {
		t.Fatal("did not ask after the time")
	}
	if c := e.card(); c.RateLimits.Primary.UsedPercent != 55 || e.f.count() != 3 {
		t.Fatalf("after the time: %+v, %d calls", c, e.f.count())
	}

	// Limits a session reports later are newer than the answer.
	later := time.Now().Add(time.Hour)
	e.r.setRateLimits("agent", &transcript.RateLimits{Primary: &transcript.RateWindow{UsedPercent: 90}}, later)
	if c := e.card(); c.RateLimits.Primary.UsedPercent != 90 || !c.AsOf.Equal(later) {
		t.Fatalf("after a session's report: %+v", c)
	}
}

// A failed attempt keeps what was last answered, says why, and is left
// alone for a minute.
func TestLiveUsageFailure(t *testing.T) {
	e := newLiveEnv(t, provider.AccountUsage{Note: "from the files"})
	e.f.set(func() (provider.AccountUsage, error) {
		return provider.AccountUsage{}, errors.New("the CLI did not answer in time")
	})
	e.r.RefreshLiveUsage(false)
	c := e.card()
	if c.Source != SourceFiles || c.LiveError != "the CLI did not answer in time" || c.Note != "from the files" || c.Refreshing {
		t.Fatalf("after a failure: %+v", c)
	}
	if e.r.RefreshLiveUsage(true) {
		t.Fatal("a failure was retried at once")
	}
	e.since(liveFailWait + time.Second)
	e.f.set(fresh(31))
	if !e.r.RefreshLiveUsage(false) {
		t.Fatal("a failure was not retried after a minute")
	}
	if c := e.card(); c.Source != SourceLive || c.LiveError != "" || c.RateLimits.Primary.UsedPercent != 31 {
		t.Fatalf("after the retry: %+v", c)
	}
	// Failing later: the last answer stays, with its time, and the reason.
	at := e.now().AsOf
	e.since(e.r.cfg.Accounts.LiveTTL() + time.Second)
	e.f.set(func() (provider.AccountUsage, error) { return provider.AccountUsage{}, errors.New("offline") })
	e.r.RefreshLiveUsage(false)
	if c := e.card(); c.Source != SourceLive || c.LiveError != "offline" || c.RateLimits.Primary.UsedPercent != 31 || !c.AsOf.Equal(at) {
		t.Fatalf("failing after an answer: %+v", c)
	}
}

// Nothing to ask on this machine is not a failure: the files' figures
// stand, with what would change that, and it is not asked again soon.
func TestLiveUsageWithoutASource(t *testing.T) {
	e := newLiveEnv(t, provider.AccountUsage{Note: "From the files."})
	e.f.set(func() (provider.AccountUsage, error) {
		return provider.AccountUsage{}, fmt.Errorf("%w: Install the helper to see the plan.", provider.ErrNoLiveSource)
	})
	e.r.RefreshLiveUsage(false)
	c := e.card()
	if c.Source != SourceFiles || c.LiveError != "" || c.Note != "From the files. Install the helper to see the plan." {
		t.Fatalf("card: %+v", c)
	}
	e.since(liveFailWait + time.Second)
	if e.r.RefreshLiveUsage(false) || e.f.count() != 1 {
		t.Fatal("asked again after a minute, as if it had failed")
	}
}

func TestLiveUsageOffAndSignedOut(t *testing.T) {
	// Turned off: the CLI is never asked.
	e := newLiveEnv(t, provider.AccountUsage{Note: "from the files"})
	off := false
	e.r.cfg.Accounts.Live = &off
	e.f.set(fresh(31))
	if e.r.RefreshLiveUsage(true) || e.f.count() != 0 {
		t.Fatal("asked although live usage is off")
	}
	if c := e.now(); c.Source != SourceFiles || c.Refreshing {
		t.Fatalf("card: %+v", c)
	}

	// Nobody signed in: nothing to ask about.
	f := &liveFake{acctFake: &acctFake{Fake: &providertest.Fake{ID: "agent", Home: t.TempDir()}}}
	if err := os.MkdirAll(f.Store(), 0o755); err != nil {
		t.Fatal(err)
	}
	r, _ := fakeRegistry(t, f)
	r.discoverProfiles(nil)
	r.acctMu.Lock()
	r.applyProviderAccountsLocked(r.readProviderAccounts(time.Now()))
	r.acctMu.Unlock()
	if r.RefreshLiveUsage(true) || f.count() != 0 {
		t.Fatal("asked with nobody signed in")
	}
}

// An answer about one account is not shown for another.
func TestLiveUsageFollowsTheAccount(t *testing.T) {
	e := newLiveEnv(t, provider.AccountUsage{Note: "from the files"})
	e.f.set(fresh(31))
	e.r.RefreshLiveUsage(false)
	if c := e.card(); c.Source != SourceLive {
		t.Fatalf("card: %+v", c)
	}
	e.f.email = "other@example.com"
	e.r.acctMu.Lock()
	e.r.applyProviderAccountsLocked(e.r.readProviderAccounts(time.Now()))
	e.r.acctMu.Unlock()
	if c := e.now(); c.Email != "other@example.com" || c.Source != SourceFiles || c.RateLimits != nil || len(c.Limits) != 0 {
		t.Fatalf("after the account changed: %+v", c)
	}
	// And it is asked about at once, whatever was held for the old one.
	e.f.set(fresh(5))
	if !e.r.RefreshLiveUsage(false) {
		t.Fatal("the new account was not asked about")
	}
	if c := e.card(); c.RateLimits.Primary.UsedPercent != 5 || e.f.envs[len(e.f.envs)-1].Account != "other@example.com" {
		t.Fatalf("card: %+v", c)
	}
}
