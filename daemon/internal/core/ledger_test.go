package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/ledger"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

// usageFake is a fake provider whose session files say what each reply
// used: one line per reply, "id model input output".
type usageFake struct {
	*providertest.Fake
}

func (u *usageFake) UsageFiles(store string, since time.Time) []provider.UsageFile {
	var out []provider.UsageFile
	m, _ := filepath.Glob(filepath.Join(store, "*.use"))
	for _, p := range m {
		if fi, err := os.Stat(p); err == nil && !fi.ModTime().Before(since) {
			out = append(out, provider.UsageFile{Path: p, Size: fi.Size(), ModTime: fi.ModTime()})
		}
	}
	return out
}

func (u *usageFake) ScanUsage(path string, offset int64) ([]ledger.Reply, int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, offset, err
	}
	var out []ledger.Reply
	next := offset
	rest := b[offset:]
	for {
		i := indexNL(rest)
		if i < 0 {
			break
		}
		var r ledger.Reply
		if _, err := fmt.Sscanf(string(rest[:i]), "%s %s %d %d", &r.ID, &r.Model, &r.Input, &r.Output); err == nil {
			r.SessionID, r.At = filepath.Base(path), time.Now()
			out = append(out, r)
		}
		rest = rest[i+1:]
		next += int64(i + 1)
	}
	return out, next, nil
}

func indexNL(b []byte) int {
	for i, c := range b {
		if c == '\n' {
			return i
		}
	}
	return -1
}

func appendUse(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestUsageFromTheLedger(t *testing.T) {
	own := &usageFake{Fake: &providertest.Fake{ID: "tool", Home: t.TempDir()}}
	agent := &usageFake{Fake: &providertest.Fake{ID: "toolq", Home: t.TempDir()}}
	idle := &usageFake{Fake: &providertest.Fake{ID: "idle", Home: t.TempDir()}}
	for _, f := range []*usageFake{own, agent, idle} {
		if err := os.MkdirAll(f.Store(), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	state := t.TempDir()
	in, out := 0.5, 2.0
	newReg := func() *Registry {
		r, _ := fakeRegistry(t, own, agent, idle)
		r.cfg.Agents = []config.AgentConfig{{ID: "toolq", Base: "tool", Home: agent.Home, PriceIn: &in, PriceOut: &out}}
		r.SetStateDir(state)
		r.discoverProfiles(nil)
		return r
	}
	r := newReg()
	l := &acctListener{}
	r.AddListener(l)
	ctx := context.Background()

	appendUse(t, filepath.Join(own.Store(), "s1.use"), "a big 1000 100\nb small 10 1\n")
	appendUse(t, filepath.Join(agent.Store(), "q1.use"), "a qwen 2000000 500000\n")
	r.ledgerPass(ctx)
	r.setUsage(false)

	u := r.Accounts().Usage
	if u == nil || u.Today == "" || u.TZ == "" || u.Backfilling {
		t.Fatalf("usage = %+v", u)
	}
	tool := u.Agents["tool"]
	if tool == nil || tool.Today.Input != 1010 || tool.Today.Output != 101 || tool.Today.Messages != 2 || tool.D7 != tool.Today || tool.D30 != tool.Today {
		t.Fatalf("tool = %+v", tool)
	}
	// By model, the most used first.
	if len(tool.Models) != 2 || tool.Models[0].Model != "big" || tool.Models[1].Today.Input != 10 {
		t.Errorf("models = %+v", tool.Models)
	}
	if tool.Cost != nil {
		t.Error("an agent without prices has a cost")
	}
	// The agent has prices: 2M in at 0.5 and 0.5M out at 2 per million.
	q := u.Agents["toolq"]
	if q == nil || q.Today.Input != 2000000 || q.Cost == nil || q.Cost.Today != 2.0 || q.Cost.D30 != 2.0 {
		t.Fatalf("toolq = %+v cost = %+v", q, q.Cost)
	}
	// A built-in agent that was not used has no entry: only what was found
	// on the machine is listed.
	if a, ok := u.Agents["idle"]; ok {
		t.Errorf("idle = %+v", a)
	}
	if l.updates != 1 {
		t.Errorf("the app was told %d times, want once", l.updates)
	}

	// Nothing new: nothing is read again and nobody is told.
	r.ledgerPass(ctx)
	r.setUsage(false)
	if l.updates != 1 || r.Accounts().Usage.Agents["tool"].Today.Messages != 2 {
		t.Errorf("after a pass with nothing new: updates=%d", l.updates)
	}
	// More is written: only that is added.
	appendUse(t, filepath.Join(own.Store(), "s1.use"), "c big 5 5\n")
	r.ledgerPass(ctx)
	r.setUsage(false)
	if got := r.Accounts().Usage.Agents["tool"].Today; got.Input != 1015 || got.Messages != 3 {
		t.Errorf("after more was written: %+v", got)
	}

	// A restart keeps the totals and counts nothing twice.
	r.Flush()
	r2 := newReg()
	r2.ledgerPass(ctx)
	r2.setUsage(false)
	if got := r2.Accounts().Usage.Agents["tool"].Today; got.Input != 1015 || got.Messages != 3 {
		t.Errorf("after a restart: %+v", got)
	}
	// The session files are gone (the agent cleans up after 30 days): what
	// was counted stays.
	if err := os.Remove(filepath.Join(own.Store(), "s1.use")); err != nil {
		t.Fatal(err)
	}
	r2.ledgerPass(ctx)
	r2.Flush()
	r3 := newReg()
	r3.setUsage(false)
	if got := r3.Accounts().Usage.Agents["tool"].D30; got.Input != 1015 {
		t.Errorf("after the files were removed: %+v", got)
	}

	// While the first reading runs the app is told the figures are partial.
	r3.setUsage(true)
	if !r3.Accounts().Usage.Backfilling {
		t.Error("backfilling is not said")
	}
}

// Rows older than the windows are not shown, and each window has its days.
func TestUsageWindows(t *testing.T) {
	if got := dayBefore("2026-12-13", 6); got != "2026-12-07" {
		t.Errorf("six days before: %s", got)
	}
	if got := dayBefore("2026-03-01", 29); got != "2026-01-31" {
		t.Errorf("29 days before: %s", got)
	}
}

// Without a state directory there is no ledger and no usage in the view.
func TestNoLedgerWithoutAStateDirectory(t *testing.T) {
	r, _ := fakeRegistry(t, &usageFake{Fake: &providertest.Fake{ID: "tool", Home: t.TempDir()}})
	r.ledgerLoop(context.Background()) // returns at once
	r.Flush()
	if r.Accounts().Usage != nil {
		t.Error("usage without a ledger")
	}
}

// An agent the owner defined is listed even before it was used.
func TestAnUnusedAgentOfTheOwnersIsListed(t *testing.T) {
	base := &usageFake{Fake: &providertest.Fake{ID: "tool", Home: t.TempDir()}}
	agent := &basedUsageFake{usageFake: usageFake{Fake: &providertest.Fake{ID: "toolq", Home: t.TempDir()}}}
	for _, s := range []string{base.Store(), agent.Store()} {
		if err := os.MkdirAll(s, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := fakeRegistry(t, base, agent)
	r.SetStateDir(t.TempDir())
	r.discoverProfiles(nil)
	r.ledgerPass(context.Background())
	r.setUsage(false)
	u := r.Accounts().Usage
	if a := u.Agents["toolq"]; a == nil || !a.D30.Zero() {
		t.Errorf("the owner's agent: %+v", a)
	}
	if _, ok := u.Agents["tool"]; ok {
		t.Error("an unused built-in agent is listed")
	}
}

type basedUsageFake struct{ usageFake }

func (b *basedUsageFake) Base() string { return "tool" }

// What was saved under a session's old key follows it to its agent's key.
func TestMovedKey(t *testing.T) {
	base := &usageFake{Fake: &providertest.Fake{ID: "tool", Home: t.TempDir()}}
	agent := &basedUsageFake{usageFake: usageFake{Fake: &providertest.Fake{ID: "toolq", Home: t.TempDir()}}}
	r, _ := fakeRegistry(t, base, agent)
	r.upsert(Session{Key: "toolq:s1", ID: "s1", Provider: "toolq", Running: true})
	r.upsert(Session{Key: "tool:s2", ID: "s2", Provider: "tool", Running: true})
	for key, want := range map[string]string{
		"tool:s1":  "toolq:s1", // the home became the agent's
		"tool:s2":  "tool:s2",  // still the base's
		"tool:s3":  "tool:s3",  // known to neither
		"toolq:s1": "toolq:s1",
		"odd":      "odd",
	} {
		if got := r.movedKey(key); got != want {
			t.Errorf("movedKey(%q) = %q, want %q", key, got, want)
		}
	}
}
