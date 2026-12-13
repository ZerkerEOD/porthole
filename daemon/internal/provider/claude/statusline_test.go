package claude

import (
	"testing"
	"time"
)

func TestParseStatusLine(t *testing.T) {
	// The shape in Claude Code's documentation.
	feed, err := Provider{}.ParseStatusLine([]byte(`{
  "session_id": "s1", "transcript_path": "/h/.claude/projects/-w/s1.jsonl", "cwd": "/w",
  "model": {"id": "claude-opus", "display_name": "Opus"},
  "cost": {"total_cost_usd": 1.5},
  "rate_limits": {
    "five_hour": {"used_percentage": 23.5, "resets_at": 1738425600},
    "seven_day": {"used_percentage": 41.2, "resets_at": 1738857600},
    "spend_limit": {"used_percentage": 62.8, "resets_at": 1740787200, "used_usd": 314.12, "limit_usd": 500, "period": "monthly"}
  }}`))
	if err != nil {
		t.Fatal(err)
	}
	if feed.SessionID != "s1" || feed.TranscriptPath != "/h/.claude/projects/-w/s1.jsonl" || feed.RateLimits == nil {
		t.Fatalf("feed = %+v", feed)
	}
	p, s := feed.RateLimits.Primary, feed.RateLimits.Secondary
	if p == nil || p.UsedPercent != 23.5 || p.WindowMinutes != 300 || !p.ResetsAt.Equal(time.Unix(1738425600, 0)) {
		t.Errorf("five hours = %+v", p)
	}
	if s == nil || s.UsedPercent != 41.2 || s.WindowMinutes != 10080 || !s.ResetsAt.Equal(time.Unix(1738857600, 0)) {
		t.Errorf("seven days = %+v", s)
	}

	for name, tc := range map[string]struct {
		body      string
		limits    bool
		primary   bool
		secondary bool
	}{
		"before the first reply":       {body: `{"session_id":"s1","transcript_path":"/t"}`},
		"a login without allowances":   {body: `{"session_id":"s1","rate_limits":null}`},
		"an empty object":              {body: `{"session_id":"s1","rate_limits":{}}`},
		"one window only":              {body: `{"session_id":"s1","rate_limits":{"seven_day":{"used_percentage":3,"resets_at":1738857600}}}`, limits: true, secondary: true},
		"a window without a figure":    {body: `{"session_id":"s1","rate_limits":{"five_hour":{"resets_at":1738425600}}}`},
		"zero used is a figure":        {body: `{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":0,"resets_at":1738425600}}}`, limits: true, primary: true},
		"a reset time written out":     {body: `{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":9,"resets_at":"2025-02-01T16:00:00Z"}}}`, limits: true, primary: true},
		"a reset time in milliseconds": {body: `{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":9,"resets_at":1738425600000}}}`, limits: true, primary: true},
		"no reset time":                {body: `{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":9}}}`, limits: true, primary: true},
	} {
		feed, err := Provider{}.ParseStatusLine([]byte(tc.body))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		rl := feed.RateLimits
		if (rl != nil) != tc.limits || (rl != nil && ((rl.Primary != nil) != tc.primary || (rl.Secondary != nil) != tc.secondary)) {
			t.Errorf("%s: limits = %+v", name, rl)
		}
		if tc.primary && name != "no reset time" && !rl.Primary.ResetsAt.Equal(time.Unix(1738425600, 0)) {
			t.Errorf("%s: resets at %v", name, rl.Primary.ResetsAt)
		}
	}
	for _, bad := range []string{``, `not json`, `{}`, `[]`} {
		if _, err := (Provider{}).ParseStatusLine([]byte(bad)); err == nil {
			t.Errorf("%q was read as a status line input", bad)
		}
	}
}
