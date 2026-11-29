package antigravity

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// Antigravity keeps the Google sign-in in the system keyring and no file
// that names the account. Its CLI log does: each start writes the address
// it authenticated as. The newest logs are searched for that line.
const (
	accountLogs     = 8
	accountLogBytes = 256 * 1024
)

var authLineRe = regexp.MustCompile(`(?:OAuth: authenticated successfully as |applyAuthResult: email=)([^\s,]+@[^\s,]+)`)

var (
	accountMu    sync.Mutex
	accountCache = map[string]accountSeen{} // log dir -> answer for its newest log
)

type accountSeen struct {
	newest string
	email  string
}

// AccountEmail implements provider.AccountReader.
func (Provider) AccountEmail(profileDir string) string {
	dir := filepath.Join(profileDir, dataDir, "log")
	logs, err := filepath.Glob(filepath.Join(dir, "cli-*.log"))
	if err != nil || len(logs) == 0 {
		return ""
	}
	// The names carry the start time, so name order is time order.
	sort.Sort(sort.Reverse(sort.StringSlice(logs)))
	accountMu.Lock()
	c, ok := accountCache[dir]
	accountMu.Unlock()
	if ok && c.newest == logs[0] && c.email != "" {
		return c.email
	}
	if len(logs) > accountLogs {
		logs = logs[:accountLogs]
	}
	email := ""
	for _, path := range logs {
		if email = authEmail(path); email != "" {
			break
		}
	}
	accountMu.Lock()
	accountCache[dir] = accountSeen{newest: logs[0], email: email}
	accountMu.Unlock()
	return email
}

// authEmail returns the address the start of a CLI log says it signed in as.
func authEmail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, accountLogBytes))
	if err != nil {
		return ""
	}
	m := authLineRe.FindAllSubmatch(b, -1)
	if len(m) == 0 {
		return ""
	}
	return string(m[len(m)-1][1])
}

// AccountUsage implements provider.UsageReader. The CLI asks Google for the
// quota when it needs it and writes the answer nowhere, so there is nothing
// to report but that.
func (Provider) AccountUsage(string, time.Time) provider.AccountUsage {
	return provider.AccountUsage{Note: "Antigravity asks Google for its quota when it needs it and keeps no copy on this machine, so there are no usage figures to show."}
}
