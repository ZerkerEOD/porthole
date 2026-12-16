// Package config loads the daemon configuration and resolves the well-known
// directories (config, state, runtime).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the daemon configuration (~/.config/porthole/config.toml).
type Config struct {
	// Name is shown in the app as the machine name. Defaults to the hostname.
	Name string `toml:"name"`
	// Listen is "auto" (every loopback, private, CGNAT and VPN address) or an
	// explicit list of IP addresses. Public addresses are refused unless the
	// serve command is given --allow-public-bind-i-understand.
	Listen []string `toml:"listen"`
	Port   int      `toml:"port"`
	// Workspaces are parent directories scanned for git repositories.
	Workspaces []string `toml:"workspaces"`
	// Repos are individual repositories offered in the app without scanning.
	// `porthole add` records them in repos.toml; this key lets config.toml
	// list them too.
	Repos []string `toml:"repos"`
	// Profiles are extra agent home directories (CLAUDE_CONFIG_DIR,
	// CODEX_HOME, a second ~/.gemini) to watch even when no process is
	// using them.
	Profiles []string `toml:"profiles"`

	Claude      ProviderConfig `toml:"claude"`
	Codex       ProviderConfig `toml:"codex"`
	Antigravity ProviderConfig `toml:"antigravity"`
	Copilot     ProviderConfig `toml:"copilot"`
	Opencode    ProviderConfig `toml:"opencode"`
	Tmux        TmuxConfig     `toml:"tmux"`
	Crabitty    CrabittyConfig `toml:"crabitty"`
	Terminal    TerminalConfig `toml:"terminal"`
	Hooks       HooksConfig    `toml:"hooks"`
	Push        PushConfig     `toml:"push"`
	Cswap       CswapConfig    `toml:"cswap"`
	Files       FilesConfig    `toml:"files"`
	Accounts    AccountsConfig `toml:"accounts"`

	// Agents are the owner's own agents: a built-in agent's CLI run from
	// another home directory, shown and counted under a name of its own.
	Agents []AgentConfig `toml:"agent"`

	// Path is the config.toml the values came from (set by Load).
	Path string `toml:"-"`
}

// ProviderConfig toggles one CLI integration.
type ProviderConfig struct {
	Enabled *bool  `toml:"enabled"`
	Binary  string `toml:"binary"`
	// Models replaces the list of models the app offers when starting a
	// session of this agent. Each entry is what the CLI's model flag takes.
	Models []string `toml:"models"`
	// Launch is the command that starts a session in place of Binary; the
	// CLI's own flags follow it. It is the owner's wrapper around the CLI (a
	// sandbox, a script that sets keys). Read for [opencode] only: another
	// agent run from a wrapper is an [[agent]].
	Launch []string `toml:"launch"`
	// Profiles are more data folders of this agent to watch, beside its
	// default one: where a wrapper keeps the CLI's sessions. The first is
	// the one Launch uses. Read for [opencode] only.
	Profiles []string `toml:"profiles"`
}

// On reports whether the provider is enabled (default true).
func (p ProviderConfig) On() bool { return p.Enabled == nil || *p.Enabled }

// Provider returns the configuration section of the provider called name.
// A provider without a section is enabled and runs its default binary. An
// agent of the owner's runs its base's binary, offers its own models, and
// is on while both it and its base are.
func (c *Config) Provider(name string) ProviderConfig {
	switch name {
	case "claude":
		return c.Claude
	case "codex":
		return c.Codex
	case "antigravity":
		return c.Antigravity
	case "copilot":
		return c.Copilot
	case "opencode":
		return c.Opencode
	}
	if a, ok := c.Agent(name); ok {
		base := c.Provider(a.Base)
		on := base.On() && a.On()
		return ProviderConfig{Enabled: &on, Binary: base.Binary, Models: a.Models}
	}
	return ProviderConfig{}
}

// AgentConfig is one [[agent]] table: a built-in agent's CLI run from a
// home directory of its own, for instance Claude Code pointed at a model
// server of the owner's. Sessions whose files are kept under Home belong to
// this agent and not to its base.
type AgentConfig struct {
	// ID names the agent in session keys and on the wire.
	ID string `toml:"id"`
	// Label is the name the app shows; the id when left out.
	Label string `toml:"label"`
	// Base is the built-in agent whose CLI this is.
	Base string `toml:"base"`
	// Home is the CLI's home directory for this agent (for Claude Code,
	// what CLAUDE_CONFIG_DIR is set to).
	Home string `toml:"home"`
	// Launch is the command that starts a session of this agent; the
	// daemon adds the base CLI's own flags after it. It is the owner's
	// launcher, which sets the home, the server address and the key. Left
	// out, the daemon runs the base binary with the home set and nothing
	// else, which is enough when the home's own settings do the rest.
	Launch []string `toml:"launch"`
	// Models are the models the app offers for this agent.
	Models []string `toml:"models"`
	// Modes are the permission modes the app offers for this agent, in
	// the base CLI's own names, the one a session starts in first. Left
	// out, the daemon works them out from the home's settings.
	Modes []string `toml:"modes"`
	// Color is the agent's chip in the app, as #RRGGBB.
	Color   string `toml:"color"`
	Enabled *bool  `toml:"enabled"`
	// Prices per million tokens, for an estimated cost beside the token
	// counts. The cache prices default to PriceIn.
	PriceIn         *float64 `toml:"price_in"`
	PriceOut        *float64 `toml:"price_out"`
	PriceCacheRead  *float64 `toml:"price_cache_read"`
	PriceCacheWrite *float64 `toml:"price_cache_write"`
}

// On reports whether the agent is enabled (default true).
func (a AgentConfig) On() bool { return a.Enabled == nil || *a.Enabled }

// Name is what the app calls the agent.
func (a AgentConfig) Name() string {
	if a.Label != "" {
		return a.Label
	}
	return a.ID
}

// Priced reports whether any price is set, so a cost can be estimated.
func (a AgentConfig) Priced() bool { return a.PriceIn != nil || a.PriceOut != nil }

// Agent returns the [[agent]] table with the given id.
func (c *Config) Agent(id string) (AgentConfig, bool) {
	for _, a := range c.Agents {
		if a.ID == id {
			return a, true
		}
	}
	return AgentConfig{}, false
}

// agentID is what an agent id looks like: it is part of session keys, of
// routes and of terminal session names.
var agentID = regexp.MustCompile(`^[a-z][a-z0-9]{1,23}$`)

// reservedAgentIDs cannot name an agent: the built-in agents, and the
// names the app reads beside them in the daemon's list of features.
var reservedAgentIDs = map[string]bool{
	"claude": true, "codex": true, "antigravity": true, "copilot": true, "opencode": true,
	"push": true, "tmux": true, "crabitty": true, "close": true, "terminals": true,
	"run_detached": true, "files_http": true, "interrupt": true, "pending": true, "all": true,
}

var agentColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// agentMode is what a permission mode name looks like: it becomes the value
// of a flag.
var agentMode = regexp.MustCompile(`^[A-Za-z]{2,32}$`)

// checkAgents validates the [[agent]] tables and expands their homes.
// Whether a base can have agents at all is checked where the agents are
// built, by the code that knows the built-in ones.
func (c *Config) checkAgents() error {
	ids, homes := map[string]bool{}, map[string]string{}
	for i := range c.Agents {
		a := &c.Agents[i]
		where := fmt.Sprintf("agent %q", a.ID)
		switch {
		case a.ID == "":
			return fmt.Errorf("[[agent]] number %d has no id", i+1)
		case !agentID.MatchString(a.ID):
			return fmt.Errorf("%s: an id is 2 to 24 lower-case letters and digits, starting with a letter", where)
		case reservedAgentIDs[a.ID]:
			return fmt.Errorf("%s: that name is taken; choose another id", where)
		case ids[a.ID]:
			return fmt.Errorf("%s is defined twice", where)
		case a.Base == "":
			return fmt.Errorf("%s: base is missing (the built-in agent whose CLI this is, for instance \"claude\")", where)
		case strings.TrimSpace(a.Home) == "":
			return fmt.Errorf("%s: home is missing (the CLI's home directory for this agent)", where)
		case a.Color != "" && !agentColor.MatchString(a.Color):
			return fmt.Errorf("%s: color %q is not #RRGGBB", where, a.Color)
		}
		ids[a.ID] = true
		a.Home = filepath.Clean(Expand(strings.TrimSpace(a.Home)))
		if other, dup := homes[a.Home]; dup {
			return fmt.Errorf("%s: home %s already belongs to agent %q", where, a.Home, other)
		}
		homes[a.Home] = a.ID
		for _, arg := range a.Launch {
			if arg == "" {
				return fmt.Errorf("%s: launch has an empty element", where)
			}
		}
		for _, m := range a.Models {
			if strings.TrimSpace(m) == "" {
				return fmt.Errorf("%s: models has an empty element", where)
			}
		}
		for _, m := range a.Modes {
			if !agentMode.MatchString(m) {
				return fmt.Errorf("%s: mode %q is not a mode name (letters only, as the CLI's --permission-mode takes it)", where, m)
			}
		}
		for name, v := range map[string]*float64{"price_in": a.PriceIn, "price_out": a.PriceOut, "price_cache_read": a.PriceCacheRead, "price_cache_write": a.PriceCacheWrite} {
			if v != nil && *v < 0 {
				return fmt.Errorf("%s: %s is negative", where, name)
			}
		}
	}
	return nil
}

// checkProviders validates the keys of the built-in agents' sections that
// only some of them read, and expands the folders they name.
func (c *Config) checkProviders() error {
	for name, pc := range map[string]*ProviderConfig{"claude": &c.Claude, "codex": &c.Codex, "antigravity": &c.Antigravity, "copilot": &c.Copilot} {
		if len(pc.Launch) > 0 {
			return fmt.Errorf("[%s] launch is not read: to run this agent from a launcher of your own, define an [[agent]]", name)
		}
		if len(pc.Profiles) > 0 {
			return fmt.Errorf("[%s] profiles is not read: list its other homes under the top-level profiles", name)
		}
	}
	oc := &c.Opencode
	for _, arg := range oc.Launch {
		if arg == "" {
			return fmt.Errorf("[opencode] launch has an empty element")
		}
	}
	for i, d := range oc.Profiles {
		if strings.TrimSpace(d) == "" {
			return fmt.Errorf("[opencode] profiles has an empty element")
		}
		oc.Profiles[i] = filepath.Clean(Expand(strings.TrimSpace(d)))
	}
	return nil
}

// TmuxConfig names the tmux command and how spawned sessions are named.
// SessionPrefix starts the name of every session the daemon starts, in
// whichever terminal.
type TmuxConfig struct {
	Binary        string `toml:"binary"`
	SessionPrefix string `toml:"session_prefix"`
}

// CrabittyConfig toggles the Crabitty terminal and names its command.
type CrabittyConfig struct {
	Enabled *bool  `toml:"enabled"`
	Binary  string `toml:"binary"`
}

// On reports whether Crabitty is used when it is installed (default true).
func (c CrabittyConfig) On() bool { return c.Enabled == nil || *c.Enabled }

// TerminalConfig chooses the terminal sessions started from the app run
// in. Default is "tmux", "crabitty" or empty: Crabitty when it is
// installed, else tmux.
type TerminalConfig struct {
	Default string `toml:"default"`
}

// HooksConfig controls the permission broker.
type HooksConfig struct {
	// PermissionTimeoutS is how long a PermissionRequest hook waits for a phone
	// before falling back to the terminal prompt.
	PermissionTimeoutS int `toml:"permission_timeout_s"`
	// PermissionTimeoutDetachedS applies when no phone is watching, the
	// session was opened from a phone and no terminal is attached to it: the
	// hook is held this long so a push can be answered.
	PermissionTimeoutDetachedS int `toml:"permission_timeout_detached_s"`
}

// PushConfig is the opt-in relay. Empty RelayURL means push is off.
type PushConfig struct {
	RelayURL string `toml:"relay_url"`
}

// CswapConfig controls the optional claude-swap integration.
type CswapConfig struct {
	Enabled       *bool  `toml:"enabled"`
	Binary        string `toml:"binary"`
	PollIntervalS int    `toml:"poll_interval_s"`
}

// AccountsConfig controls the account view.
type AccountsConfig struct {
	// Live lets the daemon ask each agent's own CLI for the account's
	// current usage when someone opens the account view (default true).
	// Off, the view shows only what the CLIs left in their files.
	Live *bool `toml:"live"`
	// LiveTTLS is how long an answer is kept before the CLI is asked again,
	// in seconds.
	LiveTTLS int `toml:"live_ttl_s"`
}

// DefaultLiveTTLS is how long live usage is kept when the configuration
// names no time.
const DefaultLiveTTLS = 300

// LiveOn reports whether live usage is asked for (default true).
func (a AccountsConfig) LiveOn() bool { return a.Live == nil || *a.Live }

// LiveTTL is how long live usage is kept: at least 30 seconds, at most a
// day, and the default when unset.
func (a AccountsConfig) LiveTTL() time.Duration {
	s := a.LiveTTLS
	if s <= 0 {
		s = DefaultLiveTTLS
	}
	if s < 30 {
		s = 30
	}
	if s > 86400 {
		s = 86400
	}
	return time.Duration(s) * time.Second
}

// FilesConfig controls which files a paired phone can open by path, and
// how large a file it can send.
type FilesConfig struct {
	// Roots are directories whose files can be opened by path from any
	// session, besides the session's own folder, its scratchpad and the
	// uploads. An empty list turns that off.
	Roots []string `toml:"roots"`
	// MaxUploadMB is the largest file a phone can send, in megabytes.
	MaxUploadMB int `toml:"max_upload_mb"`
}

// DefaultMaxUploadMB is the upload limit when the configuration names none.
const DefaultMaxUploadMB = 250

// MaxUploadBytes is the upload limit in bytes; a value below 1 MB or above
// 16 GB falls back to the default.
func (f FilesConfig) MaxUploadBytes() int64 {
	mb := f.MaxUploadMB
	if mb < 1 || mb > 16*1024 {
		mb = DefaultMaxUploadMB
	}
	return int64(mb) << 20
}

// On reports whether cswap integration is enabled (default true, auto-detected).
func (c CswapConfig) On() bool { return c.Enabled == nil || *c.Enabled }

// Default returns the built-in defaults.
func Default() *Config {
	host, _ := os.Hostname()
	if host == "" {
		host = "porthole"
	}
	return &Config{
		Name:        host,
		Listen:      []string{"auto"},
		Port:        7433,
		Workspaces:  []string{},
		Repos:       []string{},
		Tmux:        TmuxConfig{Binary: "tmux", SessionPrefix: "ph"},
		Crabitty:    CrabittyConfig{Binary: "crabitty"},
		Hooks:       HooksConfig{PermissionTimeoutS: 60, PermissionTimeoutDetachedS: 300},
		Cswap:       CswapConfig{Binary: "cswap", PollIntervalS: 150},
		Files:       FilesConfig{Roots: []string{"~", "/tmp"}, MaxUploadMB: DefaultMaxUploadMB},
		Accounts:    AccountsConfig{LiveTTLS: DefaultLiveTTLS},
		Claude:      ProviderConfig{Binary: "claude"},
		Codex:       ProviderConfig{Binary: "codex"},
		Antigravity: ProviderConfig{Binary: "agy"},
		Copilot:     ProviderConfig{Binary: "copilot"},
		Opencode:    ProviderConfig{Binary: "opencode"},
	}
}

// Load reads path (or the default location when empty) over the defaults,
// then merges the CLI-managed repos.toml next to it. A missing file is not
// an error.
func Load(path string) (*Config, error) {
	cfg := Default()
	if path == "" {
		path = filepath.Join(ConfigDir(), "config.toml")
	}
	cfg.Path = path
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		md, err := toml.Decode(string(b), cfg)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		// A misspelled key in an agent's table would otherwise be dropped
		// without a word, and the agent would run without what it set.
		for _, k := range md.Undecoded() {
			if len(k) > 0 && k[0] == "agent" {
				return nil, fmt.Errorf("%s: [[agent]] has no key %q", path, k[len(k)-1])
			}
		}
	}
	if err := cfg.checkAgents(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.checkProviders(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("port %d out of range", cfg.Port)
	}
	switch cfg.Terminal.Default {
	case "", "tmux", "crabitty":
	default:
		return nil, fmt.Errorf("terminal.default %q: use \"tmux\", \"crabitty\" or leave it out", cfg.Terminal.Default)
	}
	m, err := LoadManaged(ManagedPath(path))
	if err != nil {
		return nil, err
	}
	cfg.Workspaces = expandAll(cfg.Workspaces, m.Workspaces)
	cfg.Repos = expandAll(cfg.Repos, m.Repos)
	cfg.Profiles = expandAll(cfg.Profiles)
	return cfg, nil
}

// expandAll expands and de-duplicates the lists in order.
func expandAll(lists ...[]string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range lists {
		for _, p := range l {
			if strings.TrimSpace(p) == "" {
				continue
			}
			e := Expand(p)
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	return out
}

// Managed is repos.toml: the lists `porthole add` and `porthole remove`
// maintain, kept apart from config.toml so a hand-written file is never
// rewritten.
type Managed struct {
	Repos      []string `toml:"repos"`
	Workspaces []string `toml:"workspaces"`
}

// ManagedPath is repos.toml next to the given config.toml.
func ManagedPath(configPath string) string {
	if configPath == "" {
		configPath = filepath.Join(ConfigDir(), "config.toml")
	}
	return filepath.Join(filepath.Dir(configPath), "repos.toml")
}

// LoadManaged reads repos.toml; a missing file yields empty lists.
func LoadManaged(path string) (Managed, error) {
	var m Managed
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return m, err
	}
	if _, err := toml.Decode(string(b), &m); err != nil {
		return m, fmt.Errorf("parse %s: %w", path, err)
	}
	return m, nil
}

const managedHeader = "# Written by `porthole add` and `porthole remove`. Edit config.toml for everything else.\n"

// SaveManaged writes repos.toml atomically with mode 0600.
func SaveManaged(path string, m Managed) error {
	if m.Repos == nil {
		m.Repos = []string{}
	}
	if m.Workspaces == nil {
		m.Workspaces = []string{}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var buf strings.Builder
	buf.WriteString(managedHeader)
	if err := toml.NewEncoder(&buf).Encode(m); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(buf.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AddManaged records dir as a repository (or a workspace) in repos.toml.
// It reports false when the entry was already present.
func AddManaged(path, dir string, workspace bool) (bool, error) {
	m, err := LoadManaged(path)
	if err != nil {
		return false, err
	}
	list := &m.Repos
	if workspace {
		list = &m.Workspaces
	}
	for _, p := range *list {
		if Expand(p) == dir {
			return false, nil
		}
	}
	*list = append(*list, dir)
	return true, SaveManaged(path, m)
}

// RemoveManaged drops dir from both lists in repos.toml. It reports false
// when nothing matched.
func RemoveManaged(path, dir string) (bool, error) {
	m, err := LoadManaged(path)
	if err != nil {
		return false, err
	}
	removed := false
	filter := func(l []string) []string {
		out := l[:0:0]
		for _, p := range l {
			if Expand(p) == dir {
				removed = true
				continue
			}
			out = append(out, p)
		}
		return out
	}
	m.Repos, m.Workspaces = filter(m.Repos), filter(m.Workspaces)
	if !removed {
		return false, nil
	}
	return true, SaveManaged(path, m)
}

// Expand resolves a leading ~ and environment variables.
func Expand(p string) string {
	p = os.ExpandEnv(p)
	if strings.HasPrefix(p, "~/") || p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	return filepath.Clean(p)
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return filepath.Join(v, "porthole")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, fallback, "porthole")
}

// ConfigDir is where config.toml lives.
func ConfigDir() string { return xdg("XDG_CONFIG_HOME", ".config") }

// StateDir holds the TLS key, device store and cursors (0700).
func StateDir() string { return xdg("XDG_STATE_HOME", filepath.Join(".local", "state")) }

// RuntimeDir holds the control socket (0700). Falls back to StateDir/run when
// XDG_RUNTIME_DIR is unset (macOS).
func RuntimeDir() string {
	var dir string
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		dir = filepath.Join(v, "porthole")
	} else {
		dir = filepath.Join(StateDir(), "run")
	}
	// Unix socket paths are limited to ~104 bytes; fall back to the temp dir.
	if len(filepath.Join(dir, "porthole.sock")) > 100 {
		dir = filepath.Join(os.TempDir(), fmt.Sprintf("porthole-%d", os.Getuid()))
	}
	return dir
}

// SocketPath is the local control/hook socket.
func SocketPath() string { return filepath.Join(RuntimeDir(), "porthole.sock") }

// EnsureDirs creates the state and runtime dirs with 0700.
func EnsureDirs() error {
	for _, d := range []string{ConfigDir(), StateDir(), RuntimeDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}
