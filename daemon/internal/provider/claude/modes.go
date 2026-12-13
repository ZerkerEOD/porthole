package claude

import (
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/hooks"
)

// startModes are the permission modes a session can be started in from the
// app, in the order they are offered. The CLI has two more, which are left
// out on purpose: one refuses every prompt and one skips every check.
var startModes = []string{"default", "plan", "acceptEdits", "auto"}

// modeName is a mode as the daemon and the app name it. The CLI has called
// its first mode "manual" since it stopped calling it "default", and takes
// either.
func modeName(m string) string {
	if m == "manual" {
		return "default"
	}
	return m
}

// modes are the permission modes offered for this provider: the ones the
// owner listed for an agent, or else what the home's own settings allow.
func (p Provider) modes() []string {
	if p.agent != nil && len(p.agent.Modes) > 0 {
		out := make([]string, 0, len(p.agent.Modes))
		for _, m := range p.agent.Modes {
			out = append(out, modeName(m))
		}
		return out
	}
	return homeModes(p.DefaultProfileDir())
}

// modeCache keeps what a home's settings allow for a moment: the modes are
// asked for on every scan and the file seldom changes.
var modeCache struct {
	sync.Mutex
	m map[string]modeEntry
}

type modeEntry struct {
	modes []string
	at    time.Time
}

const modeTTL = 20 * time.Second

func homeModes(home string) []string {
	now := time.Now()
	modeCache.Lock()
	defer modeCache.Unlock()
	if e, ok := modeCache.m[home]; ok && now.Sub(e.at) < modeTTL {
		return e.modes
	}
	doc, _ := hooks.ClaudeSettings(home)
	modes := modesFor(doc)
	if modeCache.m == nil {
		modeCache.m = map[string]modeEntry{}
	}
	modeCache.m[home] = modeEntry{modes: modes, at: now}
	return modes
}

// modesFor works out the modes from a home's settings.json:
//
//   - Auto is left out when the settings switch it off. The CLI looks for
//     the value "disable" under disableAutoMode, at the top or under
//     permissions, and that is what is looked for here.
//   - The mode the settings name as the default comes first, since that is
//     the one a session starts in when the app asks for none.
//
// Settings from other places (a project's, an organisation's) are not
// read; an agent whose modes differ from what this finds lists them in the
// daemon's configuration.
func modesFor(doc map[string]any) []string {
	perms, _ := doc["permissions"].(map[string]any)
	autoOff := doc["disableAutoMode"] == "disable" || perms["disableAutoMode"] == "disable"
	first, _ := perms["defaultMode"].(string)
	first = modeName(first)
	out := make([]string, 0, len(startModes))
	for _, m := range startModes {
		if m == "auto" && autoOff {
			continue
		}
		out = append(out, m)
	}
	for i, m := range out {
		if m == first && i > 0 {
			copy(out[1:i+1], out[:i])
			out[0] = first
			break
		}
	}
	return out
}
