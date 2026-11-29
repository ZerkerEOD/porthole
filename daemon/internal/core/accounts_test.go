package core

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// acctFake is a fake provider whose files name an account and its usage.
type acctFake struct {
	*providertest.Fake
	email string
	usage provider.AccountUsage
}

func (a *acctFake) AccountEmail(string) string { return a.email }
func (a *acctFake) AccountUsage(string, time.Time) provider.AccountUsage {
	return a.usage
}

// Every provider that can name its account or its usage from its own files
// gets a card in the account view, with whatever it has: rate limits,
// figures of its own, or a line saying there are none.
func TestProviderAccountsInTheSnapshot(t *testing.T) {
	seen := time.Date(2026, 5, 8, 10, 54, 0, 0, time.UTC)
	limits := &acctFake{Fake: &providertest.Fake{ID: "limits", Home: t.TempDir()}, email: "a@example.com",
		usage: provider.AccountUsage{RateLimits: &transcript.RateLimits{Plan: "plus", Primary: &transcript.RateWindow{UsedPercent: 12, WindowMinutes: 300}}, SeenAt: seen}}
	stats := &acctFake{Fake: &providertest.Fake{ID: "stats", Home: t.TempDir()}, email: "octocat",
		usage: provider.AccountUsage{Stats: []provider.AccountStat{{Label: "AI credits", Value: "1.75", Detail: "this month"}}, Note: "what these cover"}}
	noteOnly := &acctFake{Fake: &providertest.Fake{ID: "noteonly", Home: t.TempDir()}, email: "b@example.com", usage: provider.AccountUsage{Note: "no figures kept"}}
	signedOut := &acctFake{Fake: &providertest.Fake{ID: "signedout", Home: t.TempDir()}, usage: provider.AccountUsage{Note: "no figures kept"}}
	for _, f := range []*acctFake{limits, stats, noteOnly, signedOut} {
		if err := os.MkdirAll(f.Store(), 0o755); err != nil { // a home the CLI has used
			t.Fatal(err)
		}
	}
	r, _ := fakeRegistry(t, limits, stats, noteOnly, signedOut)
	r.discoverProfiles(nil)

	r.acctMu.Lock()
	changed := r.applyProviderAccountsLocked(r.readProviderAccounts(time.Now()))
	r.acctMu.Unlock()
	if !changed {
		t.Fatal("first read changed nothing")
	}
	a := r.Accounts()
	if got := a.Providers["limits"]; got == nil || got.Email != "a@example.com" || got.RateLimits == nil || got.RateLimits.Primary.UsedPercent != 12 || !got.SeenAt.Equal(seen) {
		t.Fatalf("limits: %+v", got)
	}
	if got := a.Providers["stats"]; got == nil || got.Email != "octocat" || len(got.Stats) != 1 || got.Stats[0].Value != "1.75" || got.Note != "what these cover" {
		t.Fatalf("stats: %+v", got)
	}
	if got := a.Providers["noteonly"]; got == nil || got.Note != "no figures kept" || got.RateLimits != nil {
		t.Fatalf("note only: %+v", got)
	}
	if _, ok := a.Providers["signedout"]; ok {
		t.Fatal("a provider nobody is signed in to got a card")
	}
	// The wire form the app reads.
	b, _ := json.Marshal(a.Providers["stats"])
	if want := `"stats":[{"label":"AI credits","value":"1.75","detail":"this month"}],"note":"what these cover"`; !strings.Contains(string(b), want) {
		t.Fatalf("json = %s", b)
	}

	// Reading the same again is not news.
	r.acctMu.Lock()
	changed = r.applyProviderAccountsLocked(r.readProviderAccounts(time.Now()))
	r.acctMu.Unlock()
	if changed {
		t.Fatal("an unchanged read counted as a change")
	}

	// Limits a session reported after the files' stay; older files do not
	// put the old figures back.
	later := seen.Add(48 * time.Hour)
	r.setRateLimits("limits", &transcript.RateLimits{Primary: &transcript.RateWindow{UsedPercent: 80}}, later)
	r.acctMu.Lock()
	r.applyProviderAccountsLocked(r.readProviderAccounts(time.Now()))
	r.acctMu.Unlock()
	if got := r.Accounts().Providers["limits"]; got.RateLimits.Primary.UsedPercent != 80 || !got.SeenAt.Equal(later) {
		t.Fatalf("after a live report: %+v", got)
	}
}
