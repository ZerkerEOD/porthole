package term

import (
	"context"
	"errors"
)

// Mux is the terminals of one daemon. A call that names a pane goes to the
// terminal that owns the pane id; a call that starts something names the
// terminal.
type Mux struct {
	backends []Backend
}

// NewMux returns the terminals in the order given; the first available one
// is the default for what the daemon starts.
func NewMux(backends ...Backend) *Mux { return &Mux{backends: backends} }

// Backends returns every terminal, available or not.
func (m *Mux) Backends() []Backend { return m.backends }

// Backend returns the terminal called name.
func (m *Mux) Backend(name string) (Backend, bool) {
	for _, b := range m.backends {
		if b.Name() == name {
			return b, true
		}
	}
	return nil, false
}

// Of returns the terminal that owns a pane id.
func (m *Mux) Of(paneID string) (Backend, error) {
	if ValidPaneID(paneID) {
		for _, b := range m.backends {
			if b.Owns(paneID) {
				return b, nil
			}
		}
	}
	return nil, ErrNoBackend
}

// NameOf returns the name of the terminal that owns a pane id, or "".
func (m *Mux) NameOf(paneID string) string {
	if b, err := m.Of(paneID); err == nil {
		return b.Name()
	}
	return ""
}

// Default returns the terminal new sessions start in: the one called want
// when it is available, else the first available one.
func (m *Mux) Default(ctx context.Context, want string) (Backend, error) {
	if want != "" {
		b, ok := m.Backend(want)
		if !ok {
			return nil, errors.New("unknown terminal " + want)
		}
		if !b.Available(ctx) {
			return nil, errors.New(want + " is not available")
		}
		return b, nil
	}
	for _, b := range m.backends {
		if b.Available(ctx) {
			return b, nil
		}
	}
	return nil, errors.New("no terminal available: install tmux or Crabitty")
}

// Available reports whether any terminal can be used.
func (m *Mux) Available(ctx context.Context) bool {
	for _, b := range m.backends {
		if b.Available(ctx) {
			return true
		}
	}
	return false
}

// ListPanes lists the panes of every terminal. A terminal with nothing
// running adds none; another failure is returned beside what the others
// listed.
func (m *Mux) ListPanes(ctx context.Context) ([]Pane, error) {
	var all []Pane
	var first error
	for _, b := range m.backends {
		ps, err := b.ListPanes(ctx)
		if err != nil {
			if !errors.Is(err, ErrNoServer) && first == nil {
				first = err
			}
			continue
		}
		all = append(all, ps...)
	}
	return all, first
}

// Capture reads a pane's screen.
func (m *Mux) Capture(ctx context.Context, paneID string, scrollback int) (*Screen, error) {
	b, err := m.Of(paneID)
	if err != nil {
		return nil, err
	}
	return b.Capture(ctx, paneID, scrollback)
}

// SendText types text into a pane.
func (m *Mux) SendText(ctx context.Context, paneID, text string, enter bool) error {
	b, err := m.Of(paneID)
	if err != nil {
		return err
	}
	return b.SendText(ctx, paneID, text, enter)
}

// SendSecret types a secret into a pane and presses Enter, without the
// secret ever being an argument of a process.
func (m *Mux) SendSecret(ctx context.Context, paneID, text string) error {
	if err := CheckSecret(text); err != nil {
		return err
	}
	b, err := m.Of(paneID)
	if err != nil {
		return err
	}
	ss, ok := b.(SecretSender)
	if !ok {
		return errors.New("this terminal cannot be given a secret")
	}
	return ss.SendSecret(ctx, paneID, text)
}

// SendKeys presses keys in a pane.
func (m *Mux) SendKeys(ctx context.Context, paneID string, keys []string) error {
	b, err := m.Of(paneID)
	if err != nil {
		return err
	}
	return b.SendKeys(ctx, paneID, keys)
}

// TabName returns the name of the tab that holds a pane.
func (m *Mux) TabName(ctx context.Context, paneID string) (string, error) {
	b, err := m.Of(paneID)
	if err != nil {
		return "", err
	}
	return b.TabName(ctx, paneID)
}

// Close closes a pane, its tab or its session.
func (m *Mux) Close(ctx context.Context, paneID string, scope Scope) error {
	b, err := m.Of(paneID)
	if err != nil {
		return err
	}
	if !ValidScope(scope) {
		return errors.New("terminal: unknown scope")
	}
	return b.Close(ctx, paneID, scope)
}

// Resize sets the size of a pane's tab.
func (m *Mux) Resize(ctx context.Context, paneID string, cols, rows int) error {
	b, err := m.Of(paneID)
	if err != nil {
		return err
	}
	return b.Resize(ctx, paneID, cols, rows)
}

// NewTabBeside opens a tab in the session of the terminal that owns paneID.
func (m *Mux) NewTabBeside(ctx context.Context, paneID, session, name, dir string, argv []string) (string, error) {
	b, err := m.Of(paneID)
	if err != nil {
		return "", err
	}
	return b.NewTab(ctx, session, name, dir, argv)
}

// AttachedTo reports whether a person is looking at the session that holds
// paneID. A pane of no terminal has nobody.
func (m *Mux) AttachedTo(ctx context.Context, paneID, session string) bool {
	b, err := m.Of(paneID)
	if err != nil {
		return false
	}
	return b.Attached(ctx, session)
}
