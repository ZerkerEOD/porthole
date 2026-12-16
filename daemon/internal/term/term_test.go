package term

import (
	"context"
	"errors"
	"testing"
)

func TestKeepSGR(t *testing.T) {
	for in, want := range map[string]string{
		"plain text":                "plain text",
		"\x1b[0;31mred\x1b[m":       "\x1b[0;31mred\x1b[m",
		"\x1b[38:2::1:2:3mx\x1b[0m": "\x1b[38:2::1:2:3mx\x1b[0m",
		"a\x1b]0;title\x07b":        "a]0;titleb",
		"a\x1b[2Jb\x1b[Hc":          "a[2Jb[Hc",
		"tab\there\x00\x7f\r":       "tab\there",
		"\x1b[31":                   "[31",
		"\x1b":                      "",
		"ünï\x1b[1mcode\x1b[m ‮":    "ünï\x1b[1mcode\x1b[m ‮",
	} {
		if got := KeepSGR(in); got != want {
			t.Errorf("KeepSGR(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckKeys(t *testing.T) {
	if err := CheckKeys([]string{"C-u", "x", "Enter", "-", " ", "C-x", "l"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{nil, {}, {"rm -rf /"}, {";"}, {"\x01"}, {"C-q"}, {"C-\\"}, make([]string, 33)} {
		if CheckKeys(bad) == nil {
			t.Errorf("keys %q accepted", bad)
		}
	}
}

func TestValidPaneID(t *testing.T) {
	for id, want := range map[string]bool{"%0": true, "%12": true, "c%12": true, "": false, "12": false, "%": false, "c%": false, "x%1": false, "%1;kill-server": false, "$1": false, "@1": false, "%12345678901": false} {
		if got := ValidPaneID(id); got != want {
			t.Errorf("ValidPaneID(%q) = %v", id, got)
		}
	}
}

// fake is a terminal that owns pane ids with one prefix and records calls.
type fake struct {
	name, prefix string
	up           bool
	panes        []Pane
	listErr      error
	calls        []string
}

func (f *fake) Name() string { return f.name }
func (f *fake) Owns(id string) bool {
	return len(id) > len(f.prefix) && id[:len(f.prefix)] == f.prefix && (f.prefix != "%" || id[0] == '%')
}
func (f *fake) Available(context.Context) bool            { return f.up }
func (f *fake) ListPanes(context.Context) ([]Pane, error) { return f.panes, f.listErr }
func (f *fake) Capture(_ context.Context, id string, _ int) (*Screen, error) {
	f.calls = append(f.calls, "capture "+id)
	return &Screen{Lines: []string{f.name}}, nil
}
func (f *fake) SendText(_ context.Context, id, text string, _ bool) error {
	f.calls = append(f.calls, "text "+id+" "+text)
	return nil
}
func (f *fake) SendKeys(_ context.Context, id string, _ []string) error {
	f.calls = append(f.calls, "keys "+id)
	return nil
}
func (f *fake) NewSession(context.Context, string, string, string, []string) (string, error) {
	return f.prefix + "1", nil
}
func (f *fake) NewTab(_ context.Context, session, _, _ string, _ []string) (string, error) {
	f.calls = append(f.calls, "tab "+session)
	return f.prefix + "2", nil
}
func (f *fake) TabName(context.Context, string) (string, error) { return f.name + "-tab", nil }
func (f *fake) Close(_ context.Context, id string, scope Scope) error {
	f.calls = append(f.calls, "close "+id+" "+string(scope))
	return nil
}
func (f *fake) CloseSession(context.Context, string) error { return nil }
func (f *fake) Attached(context.Context, string) bool      { return f.name == "b" }
func (f *fake) Resize(_ context.Context, id string, _, _ int) error {
	f.calls = append(f.calls, "resize "+id)
	return nil
}

func TestMuxRoutesByPaneID(t *testing.T) {
	ctx := context.Background()
	a := &fake{name: "a", prefix: "c%", up: false, panes: []Pane{{PaneID: "c%1"}}}
	b := &fake{name: "b", prefix: "%", up: true, panes: []Pane{{PaneID: "%1"}, {PaneID: "%2"}}}
	m := NewMux(a, b)

	if scr, err := m.Capture(ctx, "c%7", 0); err != nil || scr.Lines[0] != "a" {
		t.Fatalf("capture c%%7: %v %v", scr, err)
	}
	if scr, err := m.Capture(ctx, "%7", 0); err != nil || scr.Lines[0] != "b" {
		t.Fatalf("capture %%7: %v %v", scr, err)
	}
	if m.NameOf("c%7") != "a" || m.NameOf("%7") != "b" || m.NameOf("x") != "" {
		t.Fatal("NameOf")
	}
	for _, bad := range []string{"", "7", "main", "%7; kill-server", "d%7"} {
		if _, err := m.Capture(ctx, bad, 0); !errors.Is(err, ErrNoBackend) {
			t.Errorf("capture %q: %v", bad, err)
		}
		if err := m.SendText(ctx, bad, "x", false); !errors.Is(err, ErrNoBackend) {
			t.Errorf("text %q: %v", bad, err)
		}
		if err := m.Close(ctx, bad, ScopePane); !errors.Is(err, ErrNoBackend) {
			t.Errorf("close %q: %v", bad, err)
		}
	}
	if err := m.Close(ctx, "%7", "everything"); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if err := m.Close(ctx, "c%7", ScopeTab); err != nil || a.calls[len(a.calls)-1] != "close c%7 tab" {
		t.Fatalf("close: %v %v", err, a.calls)
	}
	if _, err := m.NewTabBeside(ctx, "c%7", "s", "n", "/", []string{"x"}); err != nil || a.calls[len(a.calls)-1] != "tab s" {
		t.Fatalf("new tab: %v %v", err, a.calls)
	}
	if m.AttachedTo(ctx, "c%7", "s") || !m.AttachedTo(ctx, "%7", "s") || m.AttachedTo(ctx, "nope", "s") {
		t.Fatal("AttachedTo")
	}

	// Every terminal's panes are listed; one with nothing running adds none,
	// and another failure does not hide what the others listed.
	a.listErr, a.panes = ErrNoServer, nil
	if ps, err := m.ListPanes(ctx); err != nil || len(ps) != 2 {
		t.Fatalf("list: %v %v", ps, err)
	}
	a.listErr = errors.New("boom")
	if ps, err := m.ListPanes(ctx); err == nil || len(ps) != 2 {
		t.Fatalf("list with a failure: %v %v", ps, err)
	}

	// The default is the first terminal that is available, or the one named.
	if d, err := m.Default(ctx, ""); err != nil || d.Name() != "b" {
		t.Fatalf("default: %v %v", d, err)
	}
	if _, err := m.Default(ctx, "a"); err == nil {
		t.Fatal("an unavailable terminal was the default")
	}
	if _, err := m.Default(ctx, "zsh"); err == nil {
		t.Fatal("an unknown terminal was the default")
	}
	a.up = true
	if d, _ := m.Default(ctx, ""); d.Name() != "a" {
		t.Fatal("first available terminal is not the default")
	}
	if d, _ := m.Default(ctx, "b"); d.Name() != "b" {
		t.Fatal("named default ignored")
	}
	b.up, a.up = false, false
	if _, err := m.Default(ctx, ""); err == nil || m.Available(ctx) {
		t.Fatal("no terminal, yet a default")
	}
}
