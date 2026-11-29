package antigravity

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeLog(t *testing.T, home, name, body string) {
	t.Helper()
	dir := filepath.Join(home, dataDir, "log")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// No file names the Antigravity account; the CLI's log says who it signed
// in as each time it starts.
func TestAccountEmailFromTheNewestLog(t *testing.T) {
	home := t.TempDir()
	if got := (Provider{}).AccountEmail(home); got != "" {
		t.Fatalf("no logs: %q", got)
	}
	writeLog(t, home, "cli-20261128_083016.log", "E1128 08:30:16.272348      47 errorreport.go:282] error getting token source: You are not logged into Antigravity.\n")
	if got := (Provider{}).AccountEmail(home); got != "" {
		t.Fatalf("not signed in: %q", got)
	}
	writeLog(t, home, "cli-20261128_083413.log", "I1128 08:34:20.000000     229 server_oauth.go:221] applyAuthResult: email=old@example.com, authMethod=consumer, quotaProject=\nI1128 08:34:20.100000     229 server_oauth.go:226] OAuth: authenticated successfully as old@example.com\n")
	if got := (Provider{}).AccountEmail(home); got != "old@example.com" {
		t.Fatalf("email = %q", got)
	}
	// A later start under another account wins.
	writeLog(t, home, "cli-20261129_220438.log", "I1129 22:04:40.000000     249 server_oauth.go:226] OAuth: authenticated successfully as new@example.com\n")
	if got := (Provider{}).AccountEmail(home); got != "new@example.com" {
		t.Fatalf("email = %q", got)
	}
	// A newest log without the line falls back to the one before it.
	writeLog(t, home, "cli-20261130_010000.log", "I1130 01:00:00.000000     300 quota_manager.go:68] doRefreshQuota: starting reload (force=true)\n")
	if got := (Provider{}).AccountEmail(home); got != "new@example.com" {
		t.Fatalf("email = %q", got)
	}
}

func TestAccountUsageSaysThereIsNone(t *testing.T) {
	u := Provider{}.AccountUsage(t.TempDir(), time.Now())
	if u.RateLimits != nil || len(u.Stats) != 0 || u.Note == "" {
		t.Fatalf("usage = %+v", u)
	}
}
