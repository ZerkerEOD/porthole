package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

var _ provider.LiveUsageReader = Provider{}

// ghBinary is the GitHub CLI; liveTimeout bounds one call to it.
var (
	ghBinary    = "gh"
	liveTimeout = 15 * time.Second
)

// maxLiveBody bounds the answer read from gh.
const maxLiveBody = 1 << 20

// quotaLabels names the quotas GitHub reports, in the order they are shown.
var quotaLabels = []struct{ key, label string }{
	{"premium_interactions", "Premium requests"},
	{"chat", "Chat"},
	{"completions", "Completions"},
}

// LiveUsage implements provider.LiveUsageReader. The Copilot CLI shows the
// plan's usage only inside a session (/usage) and has no command for it.
// GitHub answers the same question at /copilot_internal/user, and the
// GitHub CLI (gh) can ask with its own sign-in, so this runs `gh api` when
// gh is installed and signed in as the account Copilot uses. The figures
// are account-wide: every Copilot client counts, not this machine's CLI.
func (Provider) LiveUsage(ctx context.Context, env provider.LiveUsageEnv) (provider.AccountUsage, error) {
	gh, err := exec.LookPath(ghBinary)
	if err != nil {
		return provider.AccountUsage{}, fmt.Errorf("%w: Copilot's CLI has no command for the plan's usage. With the GitHub CLI (gh) installed and signed in as %s, this card shows it.", provider.ErrNoLiveSource, env.Account)
	}
	ctx, cancel := context.WithTimeout(ctx, liveTimeout)
	defer cancel()
	cmd := provider.ToolCommand(ctx, gh, "api", "/copilot_internal/user")
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &capWriter{b: &out, max: maxLiveBody}, &capWriter{b: &errOut, max: 4096}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return provider.AccountUsage{}, errors.New("gh did not answer in time")
		}
		msg := strings.TrimSpace(strings.SplitN(strings.TrimSpace(errOut.String()), "\n", 2)[0])
		if len(msg) > 160 {
			msg = msg[:160]
		}
		if msg == "" {
			msg = "it failed"
		}
		return provider.AccountUsage{}, errors.New("gh: " + msg)
	}
	return parseLiveUser(out.Bytes(), env.Account)
}

// capWriter keeps at most max bytes of what is written to it.
type capWriter struct {
	b   *bytes.Buffer
	max int
}

func (c *capWriter) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}

type liveQuota struct {
	Entitlement      float64 `json:"entitlement"`
	Remaining        float64 `json:"remaining"`
	PercentRemaining float64 `json:"percent_remaining"`
	Unlimited        bool    `json:"unlimited"`
	HasQuota         bool    `json:"has_quota"`
	CreditsUsed      float64 `json:"credits_used"`
}

func parseLiveUser(body []byte, account string) (provider.AccountUsage, error) {
	var user struct {
		Login     string               `json:"login"`
		Plan      string               `json:"copilot_plan"`
		SKU       string               `json:"access_type_sku"`
		Quotas    map[string]liveQuota `json:"quota_snapshots"`
		ResetDate string               `json:"quota_reset_date_utc"`
		ResetDay  string               `json:"quota_reset_date"`
	}
	if json.Unmarshal(body, &user) != nil || user.Login == "" {
		return provider.AccountUsage{}, errors.New("GitHub's answer could not be read")
	}
	if account != "" && !strings.EqualFold(user.Login, account) {
		return provider.AccountUsage{}, fmt.Errorf("%w: The GitHub CLI (gh) is signed in as %s, not as %s, the account Copilot uses, so the plan's usage is not shown.", provider.ErrNoLiveSource, clip(user.Login, 40), account)
	}
	var resets time.Time
	if t, err := time.Parse(time.RFC3339, user.ResetDate); err == nil {
		resets = t.UTC()
	} else if t, err := time.Parse("2006-01-02", user.ResetDay); err == nil {
		resets = t.UTC()
	}
	u := provider.AccountUsage{Plan: clip(user.Plan, 40), Note: "The plan's figures are GitHub's own, for the whole account: every Copilot client counts."}
	if strings.HasPrefix(user.SKU, "free") {
		u.Plan = "free"
	}
	known := map[string]bool{}
	keys := make([]struct{ key, label string }, 0, len(user.Quotas))
	for _, q := range quotaLabels {
		known[q.key] = true
		keys = append(keys, q)
	}
	var rest []string
	for k := range user.Quotas {
		if !known[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		keys = append(keys, struct{ key, label string }{k, clip(strings.ReplaceAll(k, "_", " "), 30)})
	}
	var credits float64
	for _, k := range keys {
		q, ok := user.Quotas[k.key]
		if !ok || len(u.Limits) >= 8 {
			continue
		}
		credits += q.CreditsUsed
		switch {
		case q.Unlimited:
			u.Stats = append(u.Stats, provider.AccountStat{Label: k.label, Value: "unlimited"})
		case q.Entitlement > 0:
			used := 100 - q.PercentRemaining
			if used < 0 {
				used = 0
			}
			if used > 100 {
				used = 100
			}
			u.Limits = append(u.Limits, provider.AccountLimit{
				Label:       k.label,
				UsedPercent: used,
				ResetsAt:    resets,
				Detail:      number(q.Remaining) + " of " + number(q.Entitlement) + " left",
			})
		}
	}
	if credits > 0 {
		u.Stats = append(u.Stats, provider.AccountStat{Label: "AI credits", Value: formatCredits(credits), Detail: "whole account, this period"})
	}
	return u, nil
}

func number(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
