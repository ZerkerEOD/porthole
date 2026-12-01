package copilot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// GitHub's answer for a paid plan, cut to what is read, and for the free one.
const (
	livePro  = `{"login":"Octocat","copilot_plan":"individual","access_type_sku":"monthly_subscriber","quota_snapshots":{"chat":{"unlimited":true,"entitlement":0,"remaining":0,"percent_remaining":100,"has_quota":false},"completions":{"unlimited":true,"entitlement":0,"remaining":0,"percent_remaining":100},"premium_interactions":{"unlimited":false,"entitlement":300,"remaining":140,"percent_remaining":46.7,"has_quota":true,"credits_used":12.5}},"quota_reset_date":"2027-01-01","quota_reset_date_utc":"2027-01-01T00:00:00.000Z"}`
	liveFree = `{"login":"octocat","copilot_plan":"individual","access_type_sku":"free_limited_copilot","quota_snapshots":{"chat":{"entitlement":200,"remaining":150,"percent_remaining":75,"has_quota":true},"completions":{"entitlement":2000,"remaining":2000,"percent_remaining":100,"has_quota":true},"premium_interactions":{"entitlement":0,"remaining":0,"percent_remaining":0,"has_quota":false},"zeta_new":{"entitlement":10,"remaining":1,"percent_remaining":10}},"quota_reset_date":"2027-01-01"}`
)

// fakeGH puts a stand-in gh first for this test: a script that prints body
// for `gh api /copilot_internal/user`, or does what fail says.
func fakeGH(t *testing.T, body, fail string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$1\" = api ] && [ \"$2\" = /copilot_internal/user ] || exit 9\n[ \"$GH_PROMPT_DISABLED\" = 1 ] || exit 8\n"
	if fail != "" {
		script += fail + "\n"
	} else {
		script += "cat '" + filepath.Join(dir, "body.json") + "'\n"
	}
	bin := filepath.Join(dir, "gh")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	old := ghBinary
	ghBinary = bin
	t.Cleanup(func() { ghBinary = old })
}

func TestLiveUsagePaidPlan(t *testing.T) {
	fakeGH(t, livePro, "")
	// The login is compared without regard to case.
	u, err := Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Account: "octocat"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Plan != "individual" || len(u.Limits) != 1 {
		t.Fatalf("usage = %+v", u)
	}
	l := u.Limits[0]
	if l.Label != "Premium requests" || l.UsedPercent < 53.2 || l.UsedPercent > 53.4 || l.Detail != "140 of 300 left" || !l.ResetsAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("limit = %+v", l)
	}
	// What has no limit is said to have none; credits are the account's.
	want := []provider.AccountStat{{Label: "Chat", Value: "unlimited"}, {Label: "Completions", Value: "unlimited"}, {Label: "AI credits", Value: "12.5", Detail: "whole account, this period"}}
	if len(u.Stats) != len(want) {
		t.Fatalf("stats = %+v", u.Stats)
	}
	for i := range want {
		if u.Stats[i] != want[i] {
			t.Errorf("stat %d = %+v, want %+v", i, u.Stats[i], want[i])
		}
	}
	if u.Note == "" || u.RateLimits != nil {
		t.Fatalf("usage = %+v", u)
	}
}

func TestLiveUsageFreePlan(t *testing.T) {
	fakeGH(t, liveFree, "")
	u, err := Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Account: "octocat"})
	if err != nil {
		t.Fatal(err)
	}
	// A quota with no entitlement is left out; one this build has no name
	// for comes last under its own.
	var got []string
	for _, l := range u.Limits {
		got = append(got, l.Label+"="+number(l.UsedPercent)+"|"+l.Detail)
	}
	if want := "Chat=25|150 of 200 left,Completions=0|2000 of 2000 left,zeta new=90|1 of 10 left"; strings.Join(got, ",") != want || u.Plan != "free" || len(u.Stats) != 0 {
		t.Fatalf("limits = %q, plan %q, stats %+v", got, u.Plan, u.Stats)
	}
	if !u.Limits[0].ResetsAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("resets at %s", u.Limits[0].ResetsAt)
	}
}

// With no gh, or gh signed in as someone else, there is nothing to ask:
// said as a sentence for the person, not as a failure.
func TestLiveUsageWithoutASource(t *testing.T) {
	old := ghBinary
	ghBinary = filepath.Join(t.TempDir(), "no-gh")
	_, err := Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Account: "octocat"})
	ghBinary = old
	if !errors.Is(err, provider.ErrNoLiveSource) || !strings.Contains(err.Error(), "signed in as octocat") {
		t.Fatalf("no gh: %v", err)
	}
	fakeGH(t, livePro, "")
	_, err = Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Account: "someone-else"})
	if !errors.Is(err, provider.ErrNoLiveSource) || !strings.Contains(err.Error(), "signed in as Octocat, not as someone-else") {
		t.Fatalf("another account: %v", err)
	}
}

func TestLiveUsageFailures(t *testing.T) {
	old := liveTimeout
	liveTimeout = 400 * time.Millisecond
	t.Cleanup(func() { liveTimeout = old })
	for name, c := range map[string]struct{ body, fail, want string }{
		"not signed in": {"", `echo "To get started with GitHub CLI, please run:  gh auth login" >&2; echo more >&2; exit 4`, "gh: To get started with GitHub CLI"},
		"no Copilot":    {"", `echo '{"message":"Not Found"}'; echo "gh: Not Found (HTTP 404)" >&2; exit 1`, "gh: gh: Not Found (HTTP 404)"},
		"silence":       {"", `sleep 30`, "in time"},
		"not json":      {"<html>", "", "could not be read"},
		"no login":      {`{"quota_snapshots":{}}`, "", "could not be read"},
	} {
		fakeGH(t, c.body, c.fail)
		start := time.Now()
		u, err := Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Account: "octocat"})
		if err == nil || errors.Is(err, provider.ErrNoLiveSource) || !strings.Contains(err.Error(), c.want) || len(u.Limits) != 0 {
			t.Errorf("%s: %+v, %v; want a failure with %q", name, u, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), "\n") || len(err.Error()) > 200) {
			t.Errorf("%s: error is not one short line: %q", name, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %s", name, d)
		}
	}
}
