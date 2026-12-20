package claude

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/hooks"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

var _ provider.StatusLine = Provider{}

// statusInput is the part of the document Claude Code gives its status
// line command that Porthole reads. rate_limits is there for a login to a
// plan, once the session has had a reply; each window may be missing.
type statusInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	RateLimits     *struct {
		FiveHour *statusWindow `json:"five_hour"`
		SevenDay *statusWindow `json:"seven_day"`
	} `json:"rate_limits"`
}

type statusWindow struct {
	UsedPercentage *float64        `json:"used_percentage"`
	ResetsAt       json.RawMessage `json:"resets_at"`
}

// ParseStatusLine implements provider.StatusLine.
func (Provider) ParseStatusLine(body []byte) (provider.StatusFeed, error) {
	var in statusInput
	if err := json.Unmarshal(body, &in); err != nil {
		return provider.StatusFeed{}, err
	}
	if in.SessionID == "" && in.TranscriptPath == "" {
		return provider.StatusFeed{}, errors.New("no session in the status line input")
	}
	feed := provider.StatusFeed{SessionID: in.SessionID, TranscriptPath: in.TranscriptPath}
	if in.RateLimits != nil {
		rl := &transcript.RateLimits{
			Primary:   in.RateLimits.FiveHour.window(5 * 60),
			Secondary: in.RateLimits.SevenDay.window(7 * 24 * 60),
		}
		if rl.Primary != nil || rl.Secondary != nil {
			feed.RateLimits = rl
		}
	}
	return feed, nil
}

// window turns one of the CLI's windows into the daemon's. The reset time
// is seconds since 1970 in the CLI's documentation; a time written out is
// read too.
func (w *statusWindow) window(minutes int64) *transcript.RateWindow {
	if w == nil || w.UsedPercentage == nil {
		return nil
	}
	out := &transcript.RateWindow{UsedPercent: *w.UsedPercentage, WindowMinutes: minutes}
	if len(w.ResetsAt) > 0 {
		var n float64
		var s string
		switch {
		case json.Unmarshal(w.ResetsAt, &n) == nil && n > 0:
			if n > 1e12 {
				n /= 1000 // milliseconds
			}
			if n < 1e12 {
				out.ResetsAt = time.Unix(int64(n), 0).UTC()
			}
		case json.Unmarshal(w.ResetsAt, &s) == nil && s != "":
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				out.ResetsAt = t.UTC()
			} else if sec, err := strconv.ParseInt(s, 10, 64); err == nil && sec > 0 {
				out.ResetsAt = time.Unix(sec, 0).UTC()
			}
		}
		// A number of any size is not a reset time. One beyond the year
		// 9999 cannot even be written out, which would stop every account
		// update that carries it; anything outside these years is left out.
		if y := out.ResetsAt.Year(); !out.ResetsAt.IsZero() && (y < 2020 || y > 2200) {
			out.ResetsAt = time.Time{}
		}
	}
	return out
}

func (Provider) InstallStatusLine(profileDir, binary, stateDir string) (bool, string, error) {
	return hooks.InstallClaudeStatusLine(profileDir, binary, stateDir)
}

func (Provider) UninstallStatusLine(profileDir, stateDir string) (bool, error) {
	return hooks.UninstallClaudeStatusLine(profileDir, stateDir)
}

func (Provider) StatusLineInstalled(profileDir string) bool {
	return hooks.ClaudeStatusLineInstalled(profileDir)
}

func (Provider) StatusLineBinary(profileDir string) string {
	return hooks.ClaudeStatusLineBinary(profileDir)
}
