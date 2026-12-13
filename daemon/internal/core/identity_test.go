package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

// identFake is a fake provider whose CLI says who is signed in under a
// home. base makes it an agent of the owner's built on another provider.
type identFake struct {
	*providertest.Fake
	base string
	mu   sync.Mutex
	by   map[string]provider.Identity // by home
	asks []string
}

func (f *identFake) Base() string { return f.base }
func (f *identFake) Identity(_ context.Context, _ string, home string) (provider.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, home)
	id, ok := f.by[home]
	if !ok {
		return provider.Identity{}, errors.New("no answer")
	}
	return id, nil
}

func (f *identFake) asked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asks)
}

func TestIdentitiesInTheAccountView(t *testing.T) {
	ownHome, agentHome, second := t.TempDir(), t.TempDir(), t.TempDir()
	own := &identFake{Fake: &providertest.Fake{ID: "tool", Home: ownHome}, by: map[string]provider.Identity{
		ownHome: {SignedIn: true, Email: "a@example.com", Org: "Example", Plan: "max", Auth: provider.AuthSubscription},
		second:  {SignedIn: true, Email: "b@example.com", Plan: "pro", Auth: provider.AuthSubscription},
	}}
	agent := &identFake{Fake: &providertest.Fake{ID: "toolq", Home: agentHome}, base: "tool", by: map[string]provider.Identity{agentHome: {}}}
	missing := &identFake{Fake: &providertest.Fake{ID: "gone", Home: filepath.Join(t.TempDir(), "not-there")}, by: map[string]provider.Identity{}}
	for _, f := range []*identFake{own, agent} {
		if err := os.MkdirAll(f.Store(), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := fakeRegistry(t, own, agent, missing)
	r.discoverProfiles(nil)

	// Nothing is known yet: a session has no account name, and the CLI is
	// to be asked.
	if got := r.accountFor("tool", ownHome, r.Accounts()); got != "" {
		t.Errorf("before any answer: %q", got)
	}
	select {
	case <-r.identKick:
	default:
		t.Error("a session under an unknown home did not ask for its identity")
	}

	if !r.refreshIdentities(context.Background(), false) {
		t.Fatal("the first answers changed nothing")
	}
	a := r.Accounts()
	// A built-in provider's own login is beside the other keys, never
	// among Providers, where an older app would draw it a second time.
	d := a.Direct["tool"]
	if d == nil || d.Email != "a@example.com" || d.Org != "Example" || d.Plan != "max" || d.Auth != provider.AuthSubscription || d.Home != ownHome || d.SignedOut {
		t.Fatalf("direct = %+v", d)
	}
	if _, ok := a.Providers["tool"]; ok {
		t.Error("the built-in provider's login is under Providers")
	}
	// An agent of the owner's is a card like any other; its home holds no
	// login.
	q := a.Providers["toolq"]
	if q == nil || q.Email != "" || !q.SignedOut || q.Home != agentHome {
		t.Fatalf("agent = %+v", q)
	}
	// With no figures there is nothing to call live or from files.
	if q.Source != "" {
		t.Errorf("a home without a login says its figures are %q", q.Source)
	}
	if _, ok := a.Direct["toolq"]; ok {
		t.Error("an agent is under Direct")
	}
	b, _ := json.Marshal(a)
	if !strings.Contains(string(b), `"direct":{"tool":{"email":"a@example.com"`) || !strings.Contains(string(b), `"signed_out":true`) {
		t.Errorf("wire form: %s", b)
	}
	// A home that is not there is not asked about: the CLI would create it.
	if missing.asked() != 0 {
		t.Errorf("a missing home was asked about %d times", missing.asked())
	}

	// A session is named after the login of its own home.
	if got := r.accountFor("tool", ownHome, a); got != "a@example.com" {
		t.Errorf("own home: %q", got)
	}
	if got := r.accountFor("toolq", agentHome, a); got != "" {
		t.Errorf("an agent without a login is named %q", got)
	}
	if got := r.accountFor("tool", "", a); got != "a@example.com" {
		t.Errorf("a session whose home is not known has the default home's: %q", got)
	}

	// Answers are kept: a second round asks nobody, a forced one everybody.
	n := own.asked() + agent.asked()
	if r.refreshIdentities(context.Background(), false) || own.asked()+agent.asked() != n {
		t.Error("fresh answers were asked for again")
	}
	own.mu.Lock()
	own.by[ownHome] = provider.Identity{SignedIn: true, Email: "c@example.com", Auth: provider.AuthSubscription}
	own.mu.Unlock()
	if !r.refreshIdentities(context.Background(), true) {
		t.Fatal("another login was not noticed")
	}
	if got := r.Accounts().Direct["tool"]; got.Email != "c@example.com" || got.Org != "" {
		t.Errorf("after signing in as someone else: %+v", got)
	}
}
