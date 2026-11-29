package copilot

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAccountEmailIsTheGitHubLogin(t *testing.T) {
	home := t.TempDir()
	if got := (Provider{}).AccountEmail(home); got != "" {
		t.Fatalf("no config: %q", got)
	}
	// The CLI's config starts with comment lines.
	cfg := "// User settings belong in settings.json.\n// This file is managed automatically.\n" +
		`{"loggedInUsers":[{"host":"https://github.com","login":"octocat","kind":"githubDotCom"}],"lastLoggedInUser":{"host":"https://github.com","login":"octocat"}}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (Provider{}).AccountEmail(home); got != "octocat" {
		t.Fatalf("login = %q", got)
	}
	// Signed out: the list is empty and nobody was last.
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"loggedInUsers":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (Provider{}).AccountEmail(home); got != "" {
		t.Fatalf("signed out: %q", got)
	}
}

func checkpoint(ts string, nano, reqs string) string {
	return `{"type":"session.usage_checkpoint","data":{"totalNanoAiu":` + nano + `,"totalPremiumRequests":` + reqs + `},"id":"x","timestamp":"` + ts + `"}` + "\n"
}

func writeEvents(t *testing.T, home, id, body string, mod time.Time) {
	t.Helper()
	dir := filepath.Join(home, stateDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, eventsFile)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// What the CLI's sessions on this machine used since the first of the
// month: the last running total of each session, less what it had used
// before the month began.
func TestAccountUsageAddsUpTheMonth(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	// All of it this month.
	writeEvents(t, home, "s1", checkpoint("2026-11-28T20:11:00Z", "60654000", "1")+checkpoint("2026-11-28T20:11:56Z", "177390000", "3"), now.Add(-16*time.Hour))
	// Began last month: only the part since the first counts.
	writeEvents(t, home, "s2", checkpoint("2026-10-31T23:00:00Z", "1000000000", "10")+checkpoint("2026-11-02T08:00:00Z", "1500000000", "14"), now.Add(-27*24*time.Hour))
	// Last touched in October: not this month's.
	writeEvents(t, home, "s3", checkpoint("2026-10-15T08:00:00Z", "9000000000", "90"), time.Date(2026, 10, 15, 8, 0, 0, 0, time.UTC))
	// Touched this month without using anything since.
	writeEvents(t, home, "s4", checkpoint("2026-10-20T08:00:00Z", "400000000", "4")+`{"type":"session.shutdown","data":{},"timestamp":"2026-11-03T08:00:00Z"}`+"\n", now.Add(-26*24*time.Hour))

	u := Provider{}.AccountUsage(home, now)
	if len(u.Stats) != 2 {
		t.Fatalf("stats = %+v", u.Stats)
	}
	// 0.17739 + 0.5 credits; 3 + 4 requests.
	if u.Stats[0].Label != "AI credits" || u.Stats[0].Value != "0.68" || u.Stats[1].Label != "Premium requests" || u.Stats[1].Value != "7" {
		t.Fatalf("stats = %+v", u.Stats)
	}
	if u.RateLimits != nil || u.Note == "" {
		t.Fatalf("usage = %+v", u)
	}

	// A log that grows is read again.
	writeEvents(t, home, "s1", checkpoint("2026-11-28T20:11:56Z", "177390000", "3")+checkpoint("2026-11-29T11:00:00Z", "2177390000", "5"), now.Add(-time.Hour))
	if u := (Provider{}).AccountUsage(home, now); u.Stats[0].Value != "2.68" || u.Stats[1].Value != "9" {
		t.Fatalf("after more use: %+v", u.Stats)
	}

	// Nothing used: no figures, but the note still says what is missing.
	if u := (Provider{}).AccountUsage(t.TempDir(), now); len(u.Stats) != 0 {
		t.Fatalf("empty home: %+v", u)
	}
	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, stateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if u := (Provider{}).AccountUsage(empty, now); len(u.Stats) != 0 || u.Note == "" {
		t.Fatalf("no sessions: %+v", u)
	}
}

func TestFormatCredits(t *testing.T) {
	for v, want := range map[float64]string{0.17739: "0.18", 2.4: "2.40", 12.34: "12.3", 137.5: "138"} {
		if got := formatCredits(v); got != want {
			t.Errorf("formatCredits(%v) = %q, want %q", v, got, want)
		}
	}
}
