package codex

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// How far the newest rollouts are searched for the last rate limits Codex
// was told: the newest files, and the end of each.
const (
	usageRollouts  = 5
	usageTailBytes = 512 * 1024
)

// AccountUsage implements provider.UsageReader: the rate limits in the most
// recent token_count record of the newest rollouts. Codex writes them into
// every session, so the account view has them without a session being open.
func (Provider) AccountUsage(profileDir string, _ time.Time) provider.AccountUsage {
	sessions, err := filepath.EvalSymlinks(filepath.Join(profileDir, "sessions"))
	if err != nil {
		return provider.AccountUsage{}
	}
	rollouts, err := ListRollouts(Profile{Dir: profileDir, Sessions: sessions}, 1)
	if err != nil {
		return provider.AccountUsage{}
	}
	if len(rollouts) > usageRollouts {
		rollouts = rollouts[:usageRollouts]
	}
	for _, ro := range rollouts {
		if rl, at := lastRateLimits(ro.Path); rl != nil {
			return provider.AccountUsage{RateLimits: rl, SeenAt: at}
		}
	}
	return provider.AccountUsage{}
}

// lastRateLimits returns the newest rate limits in the end of a rollout and
// the time of their record.
func lastRateLimits(path string) (*transcript.RateLimits, time.Time) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, time.Time{}
	}
	start := int64(0)
	if st.Size() > usageTailBytes {
		start = st.Size() - usageTailBytes
	}
	b, err := io.ReadAll(io.NewSectionReader(f, start, st.Size()-start))
	if err != nil {
		return nil, time.Time{}
	}
	lines := bytes.Split(b, []byte{'\n'})
	if start > 0 && len(lines) > 0 {
		lines = lines[1:] // the first line is cut
	}
	p := NewParser()
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"rate_limits"`)) {
			continue
		}
		evs, err := p.ParseLine(lines[i])
		if err != nil {
			continue
		}
		for _, ev := range evs {
			if ev.Usage != nil && ev.Usage.RateLimits != nil {
				at := ev.TS
				if at.IsZero() {
					at = st.ModTime()
				}
				return ev.Usage.RateLimits, at
			}
		}
	}
	return nil, time.Time{}
}
