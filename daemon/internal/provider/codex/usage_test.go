package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// tokenCount is a token_count record as Codex writes it, with the primary
// window at pct percent.
func tokenCount(ts, pct string) string {
	return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"output_tokens":20,"cached_input_tokens":50}},"rate_limits":{"limit_id":"codex","primary":{"used_percent":` + pct +
		`,"window_minutes":300,"resets_at":1778255640},"secondary":{"used_percent":3.0,"window_minutes":10080,"resets_at":1778842440},"plan_type":"plus"}}}` + "\n"
}

func writeRollout(t *testing.T, home, day, name, body string, mod time.Time) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "05", day)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// The account view shows Codex's limits without a session being open: they
// are in the newest rollout that has any, in its last token_count record.
func TestAccountUsageReadsTheNewestRateLimits(t *testing.T) {
	home := t.TempDir()
	old := time.Date(2026, 5, 7, 9, 0, 0, 0, time.UTC)
	writeRollout(t, home, "07", "rollout-2026-05-07T09-00-00-11111111-1111-1111-1111-111111111111.jsonl",
		tokenCount("2026-05-07T09:00:00.000Z", "7.0"), old)
	// The newest rollout: an earlier record, then the one that counts.
	writeRollout(t, home, "08", "rollout-2026-05-08T10-00-00-22222222-2222-2222-2222-222222222222.jsonl",
		tokenCount("2026-05-08T10:00:00.000Z", "7.0")+`{"timestamp":"2026-05-08T10:01:00.000Z","type":"event_msg","payload":{"type":"task_started"}}`+"\n"+tokenCount("2026-05-08T10:54:04.200Z", "42.0")+`{"timestamp":"2026-05-08T10:55:00.000Z","type":"event_msg","payload":{"type":"task_complete"}}`+"\n",
		old.Add(26*time.Hour))
	// A rollout newer still that never got as far as a token count.
	writeRollout(t, home, "09", "rollout-2026-05-09T10-00-00-33333333-3333-3333-3333-333333333333.jsonl",
		`{"timestamp":"2026-05-09T10:00:00.000Z","type":"session_meta","payload":{"id":"33333333-3333-3333-3333-333333333333","cwd":"/work"}}`+"\n",
		old.Add(50*time.Hour))

	u := Provider{}.AccountUsage(home, time.Now())
	if u.RateLimits == nil || u.RateLimits.Plan != "plus" || u.RateLimits.Primary == nil || u.RateLimits.Primary.UsedPercent != 42 {
		t.Fatalf("usage = %+v (limits %+v)", u, u.RateLimits)
	}
	if u.RateLimits.Secondary == nil || u.RateLimits.Secondary.WindowMinutes != 10080 || u.RateLimits.Primary.ResetsAt.Unix() != 1778255640 {
		t.Fatalf("windows = %+v %+v", u.RateLimits.Primary, u.RateLimits.Secondary)
	}
	if want := time.Date(2026, 5, 8, 10, 54, 4, 200_000_000, time.UTC); !u.SeenAt.Equal(want) {
		t.Fatalf("seen at %s, want %s", u.SeenAt, want)
	}

	// No sessions, or none with limits: nothing to report, no error.
	if u := (Provider{}).AccountUsage(t.TempDir(), time.Now()); u.RateLimits != nil || len(u.Stats) != 0 {
		t.Fatalf("empty home: %+v", u)
	}
}
