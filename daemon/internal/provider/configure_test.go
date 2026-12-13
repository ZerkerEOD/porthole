package provider

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
)

// famProvider is a provider that can be run as other agents; plain is one
// that cannot.
type famProvider struct {
	Provider
	name, base string
	left       []string
}

func (f famProvider) Name() string              { return f.name }
func (f famProvider) Label() string             { return strings.ToUpper(f.name) }
func (f famProvider) Base() string              { return f.base }
func (f famProvider) Match(p proc.Process) bool { return false }
func (f famProvider) WithInstances(specs []InstanceSpec) (Provider, []Provider, map[string]string) {
	base := famProvider{name: f.name}
	var insts []Provider
	skipped := map[string]string{}
	for _, sp := range specs {
		if sp.Home == "/shared" {
			skipped[sp.ID] = "its home is shared"
			continue
		}
		base.left = append(base.left, sp.Home)
		insts = append(insts, famProvider{name: sp.ID, base: f.name})
	}
	return base, insts, skipped
}

type plain struct {
	Provider
	name string
}

func (p plain) Name() string  { return p.name }
func (p plain) Label() string { return p.name }

func names() []string {
	var out []string
	for _, p := range All() {
		out = append(out, p.Name())
	}
	return out
}

func TestConfigure(t *testing.T) {
	regMu.Lock()
	saved := regAll
	regAll = nil
	regMu.Unlock()
	t.Cleanup(func() {
		regMu.Lock()
		regAll = saved
		regMu.Unlock()
	})
	Register(famProvider{name: "one"})
	Register(plain{name: "two"})

	warn, err := Configure([]InstanceSpec{
		{ID: "onea", Base: "one", Home: "/a"},
		{ID: "oneb", Base: "one", Home: "/shared"},
		{ID: "onec", Base: "one", Home: "/c"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Agents follow their base, so that the base is asked first about a
	// process and the built-in agents after it keep their places.
	if got := names(); !reflect.DeepEqual(got, []string{"one", "onea", "onec", "two"}) {
		t.Errorf("order = %v", got)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], `"oneb"`) || !strings.Contains(warn[0], "shared") {
		t.Errorf("warnings = %q", warn)
	}
	base, _ := Get("one")
	if got := base.(famProvider).left; !reflect.DeepEqual(got, []string{"/a", "/c"}) {
		t.Errorf("the base was told to leave %v", got)
	}
	if a, _ := Get("onea"); BaseOf(a) != "one" || Family(a) != "one" || BaseOf(base) != "" || Family(base) != "one" {
		t.Error("BaseOf and Family")
	}

	// A second call replaces the agents of the first.
	if _, err := Configure([]InstanceSpec{{ID: "oned", Base: "one", Home: "/d"}}); err != nil {
		t.Fatal(err)
	}
	if got := names(); !reflect.DeepEqual(got, []string{"one", "oned", "two"}) {
		t.Errorf("after a second call: %v", got)
	}
	if _, err := Configure(nil); err != nil || !reflect.DeepEqual(names(), []string{"one", "two"}) {
		t.Errorf("without agents: %v %v", names(), err)
	}
	if b, _ := Get("one"); len(b.(famProvider).left) != 0 {
		t.Error("the base still leaves homes to agents that are gone")
	}

	for want, spec := range map[string]InstanceSpec{
		"not an agent this build knows": {ID: "x1", Base: "nine", Home: "/x"},
		"cannot be run as another":      {ID: "x2", Base: "two", Home: "/x"},
		"built-in agent's":              {ID: "two", Base: "one", Home: "/x"},
	} {
		if _, err := Configure([]InstanceSpec{spec}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: err = %v, want %q", spec, err, want)
		}
	}
	// A refused configuration changes nothing.
	if got := names(); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Errorf("after refused calls: %v", got)
	}
}
