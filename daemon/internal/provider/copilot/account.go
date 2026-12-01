package copilot

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// AccountEmail implements provider.AccountReader. Copilot signs in with a
// GitHub account, so the name is a GitHub login, read from config.json. The
// token is in the system keyring and is not looked at.
func (Provider) AccountEmail(profileDir string) string {
	b, err := os.ReadFile(filepath.Join(profileDir, "config.json"))
	if err != nil {
		return ""
	}
	var c struct {
		Last *struct {
			Login string `json:"login"`
		} `json:"lastLoggedInUser"`
		Users []struct {
			Login string `json:"login"`
		} `json:"loggedInUsers"`
	}
	if json.Unmarshal(stripLineComments(b), &c) != nil {
		return ""
	}
	if c.Last != nil && c.Last.Login != "" {
		return c.Last.Login
	}
	if len(c.Users) > 0 {
		return c.Users[0].Login
	}
	return ""
}

// stripLineComments drops the lines of a JSON file that are // comments,
// which the CLI writes at the top of its config.
func stripLineComments(b []byte) []byte {
	var out [][]byte
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		if bytes.HasPrefix(bytes.TrimSpace(line), []byte("//")) {
			continue
		}
		out = append(out, line)
	}
	return bytes.Join(out, []byte{'\n'})
}

// nanoPerCredit is how many of the units in a usage checkpoint make one AI
// credit.
const nanoPerCredit = 1e9

const usageNote = "Copilot keeps no record of the allowance on this machine. These count what its CLI sessions here have used since the first of the month; Copilot in an editor or elsewhere is not in them."

// sessionUsage is the credits and premium requests one session's log shows
// for a month, cached until the log changes.
type sessionUsage struct {
	size  int64
	mtime time.Time
	month time.Time
	nano  float64
	reqs  float64
}

var (
	usageMu    sync.Mutex
	usageCache = map[string]sessionUsage{}
)

// AccountUsage implements provider.UsageReader. The CLI's files do not hold
// the account's allowance or how much of it is left, only what each session
// used: usage checkpoints with running totals. Their sum since the first of
// the month is what this machine's CLI sessions have used, which leaves out
// Copilot in an editor or on another machine.
func (Provider) AccountUsage(profileDir string, now time.Time) provider.AccountUsage {
	state := filepath.Join(profileDir, stateDir)
	entries, err := os.ReadDir(state)
	if err != nil {
		return provider.AccountUsage{}
	}
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var nano, reqs float64
	seen := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(state, e.Name(), eventsFile)
		st, err := os.Stat(path)
		if err != nil || st.ModTime().Before(month) {
			continue // nothing written this month
		}
		seen[path] = true
		usageMu.Lock()
		c, ok := usageCache[path]
		usageMu.Unlock()
		if !ok || c.size != st.Size() || !c.mtime.Equal(st.ModTime()) || !c.month.Equal(month) {
			c = sessionUsage{size: st.Size(), mtime: st.ModTime(), month: month}
			c.nano, c.reqs = usedSince(path, month)
			usageMu.Lock()
			usageCache[path] = c
			usageMu.Unlock()
		}
		nano += c.nano
		reqs += c.reqs
	}
	usageMu.Lock()
	for path := range usageCache {
		if strings.HasPrefix(path, state+string(filepath.Separator)) && !seen[path] {
			delete(usageCache, path)
		}
	}
	usageMu.Unlock()
	if nano == 0 && reqs == 0 {
		return provider.AccountUsage{Note: usageNote}
	}
	since := "CLI on this machine since " + month.Format("2 Jan")
	return provider.AccountUsage{
		Stats: []provider.AccountStat{
			{Label: "AI credits", Value: formatCredits(nano / nanoPerCredit), Detail: since},
			{Label: "Premium requests", Value: strconv.FormatFloat(reqs, 'f', -1, 64), Detail: since},
		},
		Note: usageNote,
	}
}

// usedSince reads the usage checkpoints of one session log and returns what
// the session used from since on: the last running total, less the last one
// from before since.
func usedSince(path string, since time.Time) (nano, reqs float64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	var baseNano, baseReqs, lastNano, lastReqs float64
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"session.usage_checkpoint"`)) {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Timestamp time.Time `json:"timestamp"`
			Data      struct {
				TotalNanoAiu         float64 `json:"totalNanoAiu"`
				TotalPremiumRequests float64 `json:"totalPremiumRequests"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "session.usage_checkpoint" {
			continue
		}
		if e.Timestamp.Before(since) {
			baseNano, baseReqs = e.Data.TotalNanoAiu, e.Data.TotalPremiumRequests
			continue
		}
		lastNano, lastReqs = e.Data.TotalNanoAiu, e.Data.TotalPremiumRequests
	}
	if lastNano < baseNano || lastReqs < baseReqs {
		// The totals started over (a resumed session): count what is there.
		baseNano, baseReqs = 0, 0
	}
	if lastNano == 0 && lastReqs == 0 {
		return 0, 0 // no checkpoint since
	}
	return lastNano - baseNano, lastReqs - baseReqs
}

// formatCredits writes a count of credits with the precision its size
// calls for: 0.18, 2.4, 137.
func formatCredits(v float64) string {
	switch {
	case v >= 100:
		return strconv.FormatFloat(v, 'f', 0, 64)
	case v >= 10:
		return strconv.FormatFloat(v, 'f', 1, 64)
	default:
		return strconv.FormatFloat(v, 'f', 2, 64)
	}
}
