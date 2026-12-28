package claude

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// homeEnv is the variable that points Claude Code at a home directory.
const homeEnv = "CLAUDE_CONFIG_DIR"

// family is what Claude Code itself knows about the owner's agents built on
// it: their homes, whose sessions are theirs and not its own.
type family struct {
	homes []string
}

// storeOf is where the sessions of a home are kept: the real path of its
// projects directory. Two homes that link to one directory share a store,
// and a session in a shared store cannot be told to be one home's or the
// other's, which is why ownership goes by store and not by home.
func storeOf(home string) string {
	p := filepath.Join(home, "projects")
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// taken reports whether store belongs to one of the agents.
func (f *family) taken(store string) bool {
	if f == nil {
		return false
	}
	for _, h := range f.homes {
		if storeOf(h) == store {
			return true
		}
	}
	return false
}

// inside reports whether path lies in dir.
func inside(dir, path string) bool {
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

// WithInstances implements provider.Instancer. An agent whose home keeps
// its sessions where Claude Code's own home does, or where an earlier agent
// does, is left out: its sessions could not be told apart.
func (p Provider) WithInstances(specs []provider.InstanceSpec) (provider.Provider, []provider.Provider, map[string]string) {
	fam := &family{}
	var insts []provider.Provider
	skipped := map[string]string{}
	// ~/.claude, and the home the daemon itself was started with when that
	// is another one.
	stores := map[string]string{storeOf(userHome()): "Claude Code's own", storeOf(DefaultProfileDir()): "Claude Code's own"}
	for i := range specs {
		sp := specs[i]
		st := storeOf(sp.Home)
		if whose, dup := stores[st]; dup {
			skipped[sp.ID] = sp.Home + " keeps its sessions in " + st + ", which is " + whose + "; sessions there stay with it"
			continue
		}
		stores[st] = "agent " + sp.ID + "'s"
		fam.homes = append(fam.homes, sp.Home)
		insts = append(insts, Provider{agent: &sp})
	}
	base := Provider{}
	if len(fam.homes) > 0 {
		base.fam = fam
	}
	return base, insts, skipped
}

// Base implements provider.Based.
func (p Provider) Base() string {
	if p.agent != nil {
		return Name
	}
	return ""
}

// owns reports whether the sessions kept in store are this provider's.
func (p Provider) owns(store string) bool {
	if p.agent != nil {
		return store == storeOf(p.agent.Home)
	}
	return !p.fam.taken(store)
}

// split reports whether processes and files have to be told apart by home
// at all: not while the owner has no agents built on Claude Code.
func (p Provider) split() bool { return p.agent != nil || p.fam != nil }

// userHome is ~/.claude, the home of a Claude Code process that names none.
func userHome() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude")
}

// homes remembers the home of each Claude Code process for a moment: a
// process is asked by every agent on every scan, and its environment does
// not change while it lives.
var homes struct {
	sync.Mutex
	m map[int]homeEntry
}

type homeEntry struct {
	home string
	at   time.Time
}

const homeTTL = 20 * time.Second

// homeOf returns the home directory a Claude Code process runs from.
func homeOf(pid int) string {
	now := time.Now()
	homes.Lock()
	if e, ok := homes.m[pid]; ok && now.Sub(e.at) < homeTTL {
		homes.Unlock()
		return e.home
	}
	homes.Unlock()
	home := processHome(pid)
	homes.Lock()
	if homes.m == nil {
		homes.m = map[int]homeEntry{}
	}
	if len(homes.m) > 512 {
		for k, e := range homes.m {
			if now.Sub(e.at) >= homeTTL {
				delete(homes.m, k)
			}
		}
	}
	homes.m[pid] = homeEntry{home: home, at: now}
	homes.Unlock()
	return home
}

// processHome reads a process's home from its environment. A variable so
// tests can name the home of a process that does not exist.
var processHome = func(pid int) string {
	if v := proc.EnvValue(pid, homeEnv); v != "" {
		return v
	}
	return userHome()
}

// PlansDir is where a running Claude Code process keeps its plan files:
// under the home it was started from.
func (Provider) PlansDir(pid int) string {
	if pid <= 0 {
		return ""
	}
	home := homeOf(pid)
	if home == "" {
		return ""
	}
	return filepath.Join(home, "plans")
}
