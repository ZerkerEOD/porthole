package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// feedFake is identFake with a status line: installed says whether the
// command is in a home's settings.
type feedFake struct {
	*identFake
	installed map[string]bool
}

func (f *feedFake) ParseStatusLine([]byte) (provider.StatusFeed, error) {
	return provider.StatusFeed{}, nil
}
func (f *feedFake) InstallStatusLine(string, string, string) (bool, string, error) {
	return false, "", nil
}
func (f *feedFake) UninstallStatusLine(string, string) (bool, error) { return false, nil }
func (f *feedFake) StatusLineInstalled(home string) bool             { return f.installed[home] }
func (f *feedFake) StatusLineBinary(string) string                   { return "" }

func limits(five, week float64) *transcript.RateLimits {
	reset := time.Now().Add(2 * time.Hour).Truncate(time.Second).UTC()
	return &transcript.RateLimits{
		Primary:   &transcript.RateWindow{UsedPercent: five, WindowMinutes: 300, ResetsAt: reset},
		Secondary: &transcript.RateWindow{UsedPercent: week, WindowMinutes: 10080, ResetsAt: reset.Add(48 * time.Hour)},
	}
}

// acctListener counts the account updates the app would be sent.
type acctListener struct {
	listenerFuncs
	updates int
}

func (l *acctListener) AccountsUpdated(AccountsSnapshot) { l.updates++ }

func TestTheQuotaFeed(t *testing.T) {
	home := t.TempDir()
	tool := &feedFake{identFake: &identFake{Fake: &providertest.Fake{ID: "tool", Home: home}, by: map[string]provider.Identity{
		home: {SignedIn: true, Email: "A@example.com", Plan: "max", Auth: provider.AuthSubscription},
	}}, installed: map[string]bool{}}
	if err := os.MkdirAll(tool.Store(), 0o755); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	newReg := func() (*Registry, *acctListener) {
		r, _ := fakeRegistry(t, tool)
		r.SetStateDir(state)
		r.discoverProfiles(nil)
		r.refreshIdentities(context.Background(), true)
		l := &acctListener{}
		r.AddListener(l)
		return r, l
	}
	r, l := newReg()
	transcriptPath := filepath.Join(r.profilesOf("tool")[0].Store, "s1.jsonl")

	// Before anything: the login is known, and the sheet can say the
	// command is not installed.
	if d := r.Accounts().Direct["tool"]; d == nil || d.RateLimits != nil || d.QuotaFeed != FeedOff {
		t.Fatalf("before: %+v", d)
	}
	// Installed, and no session has reported yet.
	tool.installed[home] = true
	r.quota.instMu.Lock()
	r.quota.installed = map[string]instEntry{}
	r.quota.instMu.Unlock()
	if d := r.Accounts().Direct["tool"]; d.QuotaFeed != FeedWaiting {
		t.Errorf("installed and waiting: %+v", d)
	}

	r.StatusFeed(tool, provider.StatusFeed{SessionID: "s1", TranscriptPath: transcriptPath, RateLimits: limits(23.5, 41.2)})
	d := r.Accounts().Direct["tool"]
	if d.RateLimits == nil || d.RateLimits.Primary.UsedPercent != 23.5 || d.RateLimits.Secondary.UsedPercent != 41.2 {
		t.Fatalf("after a report: %+v", d)
	}
	if d.Source != SourceStatusLine || d.QuotaFeed != FeedOn || d.AsOf.IsZero() || time.Since(d.AsOf) > time.Minute || d.RateLimits.Plan != "max" {
		t.Errorf("source=%q feed=%q as_of=%v plan=%q", d.Source, d.QuotaFeed, d.AsOf, d.RateLimits.Plan)
	}
	if l.updates != 1 {
		t.Errorf("the app was told %d times, want once", l.updates)
	}
	// The same figures again are not news; a report without figures (a
	// session before its first reply) wipes nothing.
	r.StatusFeed(tool, provider.StatusFeed{SessionID: "s2", TranscriptPath: transcriptPath, RateLimits: limits(23.5, 41.2)})
	r.StatusFeed(tool, provider.StatusFeed{SessionID: "s3", TranscriptPath: transcriptPath})
	if l.updates != 1 || r.Accounts().Direct["tool"].RateLimits == nil {
		t.Errorf("updates = %d, limits = %+v", l.updates, r.Accounts().Direct["tool"].RateLimits)
	}

	// The figures outlive a restart, and are the account's whatever case
	// its name is written in.
	r2, _ := newReg()
	if d := r2.Accounts().Direct["tool"]; d.RateLimits == nil || d.RateLimits.Primary.UsedPercent != 23.5 || d.Source != SourceStatusLine {
		t.Errorf("after a restart: %+v", d)
	}
	// Signed in as someone else: the other account's figures are not shown.
	tool.mu.Lock()
	tool.by[home] = provider.Identity{SignedIn: true, Email: "b@example.com", Auth: provider.AuthSubscription}
	tool.mu.Unlock()
	r2.refreshIdentities(context.Background(), true)
	if d := r2.Accounts().Direct["tool"]; d.RateLimits != nil || d.QuotaFeed != FeedWaiting {
		t.Errorf("another login shows the first one's figures: %+v", d)
	}
	// A key has no allowances: nothing is said about the feed.
	tool.mu.Lock()
	tool.by[home] = provider.Identity{SignedIn: true, Auth: "api_key"}
	tool.mu.Unlock()
	r2.refreshIdentities(context.Background(), true)
	if d := r2.Accounts().Direct["tool"]; d.QuotaFeed != "" || d.RateLimits != nil {
		t.Errorf("a key: %+v", d)
	}

	// Figures older than the longest window are dropped.
	r.acctMu.Lock()
	for _, e := range r.quota.entries {
		e.At = time.Now().Add(-quotaKeep - time.Hour)
	}
	r.saveQuotaLocked()
	r.acctMu.Unlock()
	tool.mu.Lock()
	tool.by[home] = provider.Identity{SignedIn: true, Email: "a@example.com", Auth: provider.AuthSubscription}
	tool.mu.Unlock()
	r3, _ := newReg()
	if d := r3.Accounts().Direct["tool"]; d.RateLimits != nil {
		t.Errorf("stale figures were kept: %+v", d)
	}
}

// Without a state directory nothing is written anywhere.
func TestTheQuotaFeedWritesNothingUnasked(t *testing.T) {
	home := t.TempDir()
	tool := &feedFake{identFake: &identFake{Fake: &providertest.Fake{ID: "tool", Home: home}, by: map[string]provider.Identity{home: {SignedIn: true, Email: "a@example.com", Auth: provider.AuthSubscription}}}, installed: map[string]bool{}}
	r, _ := fakeRegistry(t, tool)
	r.refreshIdentities(context.Background(), true)
	r.StatusFeed(tool, provider.StatusFeed{SessionID: "s1", RateLimits: limits(1, 2)})
	if r.quota.path != "" {
		t.Fatalf("path = %q", r.quota.path)
	}
	if d := r.Accounts().Direct["tool"]; d == nil || d.RateLimits == nil {
		t.Errorf("figures are still shown: %+v", d)
	}
}
