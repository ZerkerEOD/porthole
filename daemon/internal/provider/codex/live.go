package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

var _ provider.LiveUsageReader = Provider{}

// liveTimeout bounds one exchange with the CLI's app server. It answers in
// one to three seconds, and took seven on a machine busy with other work;
// the rest is room for a slow start or network.
var liveTimeout = 25 * time.Second

// maxLiveLine bounds one message read from the app server.
const maxLiveLine = 1 << 20

// LiveUsage implements provider.LiveUsageReader. The CLI can run as a local
// server speaking JSON-RPC on its standard streams (`codex app-server`),
// and one of its requests, account/rateLimits/read, returns the account's
// rate limits as the service has them now: the figures the usage page on
// the web shows, whichever surface used them up. The CLI signs the request
// with its own stored sign-in.
func (Provider) LiveUsage(ctx context.Context, env provider.LiveUsageEnv) (provider.AccountUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, liveTimeout)
	defer cancel()
	cmd := provider.ToolCommand(ctx, env.Binary, "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+env.ProfileDir)
	// Not a project folder: nothing there for the server to load or trust.
	cmd.Dir = env.ProfileDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return provider.AccountUsage{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return provider.AccountUsage{}, err
	}
	if err := cmd.Start(); err != nil {
		return provider.AccountUsage{}, errors.New("could not start codex")
	}
	defer func() {
		cancel() // ends the server; it has no other way to be told to stop
		_ = cmd.Wait()
	}()
	send := func(msg string) error {
		_, err := io.WriteString(stdin, msg+"\n")
		return err
	}
	if err := send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"porthole","title":"Porthole","version":"1"}}}`); err != nil {
		return provider.AccountUsage{}, errors.New("codex did not take the request")
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), maxLiveLine)
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil || len(msg.ID) == 0 || (msg.Result == nil && msg.Error == nil) {
			continue // a notification, or a request of the server's own
		}
		switch strings.Trim(string(msg.ID), `"`) {
		case "1":
			if msg.Error != nil {
				return provider.AccountUsage{}, errors.New("codex refused the request: " + clipLive(msg.Error.Message))
			}
			if send(`{"jsonrpc":"2.0","method":"initialized"}`) != nil || send(`{"jsonrpc":"2.0","id":2,"method":"account/rateLimits/read"}`) != nil {
				return provider.AccountUsage{}, errors.New("codex did not take the request")
			}
		case "2":
			if msg.Error != nil {
				return provider.AccountUsage{}, errors.New(clipLive(msg.Error.Message))
			}
			return parseLiveLimits(msg.Result)
		}
	}
	if ctx.Err() != nil {
		return provider.AccountUsage{}, errors.New("codex did not answer in time")
	}
	return provider.AccountUsage{}, errors.New("codex gave no answer; this version may not have the request")
}

func clipLive(s string) string {
	s = strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	if len(s) > 160 {
		s = s[:160]
	}
	if s == "" {
		s = "no reason given"
	}
	return s
}

// liveWindow and liveSnapshot are the parts of account/rateLimits/read that
// are used.
type liveWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int64   `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt"`
}

type liveSnapshot struct {
	LimitID   string      `json:"limitId"`
	LimitName string      `json:"limitName"`
	Primary   *liveWindow `json:"primary"`
	Secondary *liveWindow `json:"secondary"`
	PlanType  string      `json:"planType"`
	Credits   *struct {
		HasCredits bool   `json:"hasCredits"`
		Unlimited  bool   `json:"unlimited"`
		Balance    string `json:"balance"`
	} `json:"credits"`
}

func (w *liveWindow) rate() *transcript.RateWindow {
	if w == nil {
		return nil
	}
	rw := &transcript.RateWindow{UsedPercent: w.UsedPercent, WindowMinutes: w.WindowDurationMins}
	if w.ResetsAt > 0 {
		rw.ResetsAt = time.Unix(w.ResetsAt, 0).UTC()
	}
	return rw
}

// windowName is what a window of that many minutes is called.
func windowName(mins int64) string {
	switch {
	case mins <= 0:
		return ""
	case mins%1440 == 0:
		return strconv.FormatInt(mins/1440, 10) + "d"
	case mins%60 == 0:
		return strconv.FormatInt(mins/60, 10) + "h"
	}
	return strconv.FormatInt(mins, 10) + "m"
}

func parseLiveLimits(result json.RawMessage) (provider.AccountUsage, error) {
	var res struct {
		RateLimits *liveSnapshot            `json:"rateLimits"`
		ByID       map[string]*liveSnapshot `json:"rateLimitsByLimitId"`
		Resets     *struct {
			Available int `json:"availableCount"`
		} `json:"rateLimitResetCredits"`
	}
	if json.Unmarshal(result, &res) != nil || res.RateLimits == nil {
		return provider.AccountUsage{}, errors.New("codex answered without rate limits")
	}
	main := res.RateLimits
	if main.Primary == nil && main.Secondary == nil {
		return provider.AccountUsage{}, errors.New("codex answered without rate limits")
	}
	u := provider.AccountUsage{
		RateLimits: &transcript.RateLimits{Plan: main.PlanType, Primary: main.Primary.rate(), Secondary: main.Secondary.rate()},
		Plan:       main.PlanType,
	}
	// Limits of their own that some models or features have.
	ids := make([]string, 0, len(res.ByID))
	for id := range res.ByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := res.ByID[id]
		if s == nil || id == main.LimitID || len(u.Limits) >= 6 {
			continue
		}
		name := s.LimitName
		if name == "" {
			name = id
		}
		if len(name) > 40 {
			name = name[:40]
		}
		for _, w := range []*liveWindow{s.Primary, s.Secondary} {
			if rw := w.rate(); rw != nil {
				u.Limits = append(u.Limits, provider.AccountLimit{Label: strings.TrimSpace(name + " " + windowName(rw.WindowMinutes)), UsedPercent: rw.UsedPercent, ResetsAt: rw.ResetsAt})
			}
		}
	}
	if c := main.Credits; c != nil && (c.HasCredits || c.Unlimited) {
		v := c.Balance
		if c.Unlimited {
			v = "unlimited"
		}
		if len(v) <= 24 && v != "" {
			u.Stats = append(u.Stats, provider.AccountStat{Label: "Credits", Value: v})
		}
	}
	if res.Resets != nil && res.Resets.Available > 0 {
		u.Stats = append(u.Stats, provider.AccountStat{Label: "Limit resets", Value: strconv.Itoa(res.Resets.Available), Detail: "granted, not used"})
	}
	return u, nil
}
