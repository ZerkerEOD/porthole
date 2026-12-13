package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedMergeAddRemove(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("workspaces = [\""+dir+"/ws\"]\nrepos = [\""+dir+"/hand\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mp := ManagedPath(cfgPath)
	if mp != filepath.Join(dir, "repos.toml") {
		t.Fatal("managed path", mp)
	}
	added, err := AddManaged(mp, dir+"/repo1", false)
	if err != nil || !added {
		t.Fatal("add", added, err)
	}
	if added, _ := AddManaged(mp, dir+"/repo1", false); added {
		t.Fatal("duplicate add should report false")
	}
	if _, err := AddManaged(mp, dir+"/ws2", true); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(mp)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("repos.toml mode", err, st.Mode())
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want := func(got []string, exp ...string) {
		t.Helper()
		if len(got) != len(exp) {
			t.Fatalf("got %v want %v", got, exp)
		}
		for i := range exp {
			if got[i] != exp[i] {
				t.Fatalf("got %v want %v", got, exp)
			}
		}
	}
	want(cfg.Workspaces, dir+"/ws", dir+"/ws2")
	want(cfg.Repos, dir+"/hand", dir+"/repo1")
	if cfg.Path != cfgPath {
		t.Fatal("Path not recorded")
	}
	removed, err := RemoveManaged(mp, dir+"/repo1")
	if err != nil || !removed {
		t.Fatal("remove", removed, err)
	}
	if removed, _ := RemoveManaged(mp, dir+"/hand"); removed {
		t.Fatal("entries from config.toml must not be removable through repos.toml")
	}
	cfg, _ = Load(cfgPath)
	want(cfg.Repos, dir+"/hand")
	want(cfg.Workspaces, dir+"/ws", dir+"/ws2")
}

func TestLoadWithoutFiles(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 7433 || len(cfg.Workspaces) != 0 || len(cfg.Repos) != 0 {
		t.Fatal("defaults", cfg.Port, cfg.Workspaces, cfg.Repos)
	}
}

func loadText(t *testing.T, text string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

const chamber = `
[[agent]]
id     = "chamber"
label  = "Qwen (Chamber)"
base   = "claude"
home   = "~/.claude-q"
launch = ["fish", "-c", "claudeq $argv", "--"]
models = ["qwen3.8-flash-next"]
color  = "#7AA2F7"
price_in = 0.2
price_out = 0.6
`

func TestAgentTables(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	cfg, err := loadText(t, "[claude]\nbinary = \"/opt/claude\"\n"+chamber+"\n[[agent]]\nid = \"pod\"\nbase = \"claude\"\nhome = \"/srv/pod/\"\nenabled = false\n")
	if err != nil {
		t.Fatal(err)
	}
	a, ok := cfg.Agent("chamber")
	if !ok || a.Home != "/home/u/.claude-q" || a.Name() != "Qwen (Chamber)" || len(a.Launch) != 4 || !a.Priced() || *a.PriceOut != 0.6 {
		t.Fatalf("chamber = %+v", a)
	}
	// An agent runs its base's binary and offers its own models.
	pc := cfg.Provider("chamber")
	if !pc.On() || pc.Binary != "/opt/claude" || len(pc.Models) != 1 || pc.Models[0] != "qwen3.8-flash-next" {
		t.Errorf("Provider(chamber) = %+v", pc)
	}
	if pod, _ := cfg.Agent("pod"); pod.Home != "/srv/pod" || pod.Name() != "pod" || pod.Priced() || cfg.Provider("pod").On() {
		t.Errorf("pod = %+v on=%v", pod, cfg.Provider("pod").On())
	}
	if cfg.Provider("nobody").Binary != "" {
		t.Error("an unknown name has no configuration")
	}

	// With the base off, its agents are off.
	cfg, err = loadText(t, "[claude]\nenabled = false\n"+chamber)
	if err != nil || cfg.Provider("chamber").On() {
		t.Errorf("an agent of a disabled base is on: %v", err)
	}
}

func TestAgentTablesAreChecked(t *testing.T) {
	one := func(lines string) string { return "[[agent]]\n" + lines }
	for name, tc := range map[string]struct{ text, want string }{
		"no id":        {one("base = \"claude\"\nhome = \"/a\"\n"), "has no id"},
		"bad id":       {one("id = \"My-Agent\"\nbase = \"claude\"\nhome = \"/a\"\n"), "lower-case letters"},
		"built-in id":  {one("id = \"claude\"\nbase = \"claude\"\nhome = \"/a\"\n"), "taken"},
		"feature id":   {one("id = \"push\"\nbase = \"claude\"\nhome = \"/a\"\n"), "taken"},
		"twice":        {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\n") + one("id = \"aa\"\nbase = \"claude\"\nhome = \"/b\"\n"), "defined twice"},
		"no base":      {one("id = \"aa\"\nhome = \"/a\"\n"), "base is missing"},
		"no home":      {one("id = \"aa\"\nbase = \"claude\"\n"), "home is missing"},
		"shared home":  {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\n") + one("id = \"bb\"\nbase = \"claude\"\nhome = \"/a/\"\n"), "already belongs"},
		"empty launch": {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\nlaunch = [\"fish\", \"\"]\n"), "launch has an empty"},
		"empty model":  {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\nmodels = [\" \"]\n"), "models has an empty"},
		"bad colour":   {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\ncolor = \"blue\"\n"), "not #RRGGBB"},
		"bad mode":     {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\nmodes = [\"plan\", \"--dangerous\"]\n"), "not a mode name"},
		"negative":     {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\nprice_out = -1.0\n"), "price_out is negative"},
		"misspelled":   {one("id = \"aa\"\nbase = \"claude\"\nhome = \"/a\"\nlauncher = [\"x\"]\n"), `no key "launcher"`},
	} {
		_, err := loadText(t, tc.text)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to say %q", name, err, tc.want)
		}
	}
}
