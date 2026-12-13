package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func TestParseAuthStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want provider.Identity
		err  bool
	}{
		"a subscription": {
			out:  `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"a@example.com","orgName":"Example","subscriptionType":"max","planTier":"other"}`,
			want: provider.Identity{SignedIn: true, Email: "a@example.com", Org: "Example", Plan: "max", Auth: provider.AuthSubscription},
		},
		"a key keeps the CLI's own word": {
			out:  `{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}`,
			want: provider.Identity{SignedIn: true, Auth: "api_key"},
		},
		"nobody signed in": {out: `{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}`, want: provider.Identity{}},
		"a line before it": {out: "warning: something\n{\"loggedIn\":false}", want: provider.Identity{}},
		"nothing":          {out: "", err: true},
		"not JSON":         {out: "Not logged in", err: true},
		"another shape":    {out: `{"error":"x"}`, err: true},
	} {
		got, err := parseAuthStatus([]byte(tc.out))
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("%s: got %+v err=%v, want %+v err=%v", name, got, err, tc.want, tc.err)
		}
	}
}

// The CLI is asked about one home: nothing in the daemon's own environment
// may send it to another home, another server or another login.
func TestIdentityEnv(t *testing.T) {
	got := identityEnv([]string{"PATH=/bin", "HOME=/h", "CLAUDE_CONFIG_DIR=/other", "ANTHROPIC_BASE_URL=http://x", "ANTHROPIC_AUTH_TOKEN=secret", "CLAUDE_CODE_OAUTH_TOKEN=secret", "CLAUDE_CODE_USE_BEDROCK=1"}, "/home/q")
	want := "PATH=/bin HOME=/h CLAUDE_CONFIG_DIR=/home/q"
	if strings.Join(got, " ") != want {
		t.Errorf("env = %q, want %q", got, want)
	}
	// ~/.claude is asked about the way its own sessions run: with no home
	// named. Naming it makes the CLI look for the account in another file.
	t.Setenv("HOME", "/h")
	got = identityEnv([]string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/other"}, "/h/.claude/")
	if strings.Join(got, " ") != "PATH=/bin" {
		t.Errorf("for the default home: env = %q", got)
	}
}

// A fake CLI that records its environment and answers as told.
func fakeAuthCLI(t *testing.T, answer string, exit int) (bin, envFile string) {
	t.Helper()
	dir := t.TempDir()
	envFile = filepath.Join(dir, "env")
	bin = filepath.Join(dir, "claude")
	script := "#!/bin/sh\necho \"$1 $2 $3 home=$CLAUDE_CONFIG_DIR token=$ANTHROPIC_AUTH_TOKEN\" > " + envFile + "\ncat <<'JSON'\n" + answer + "\nJSON\nexit " + string(rune('0'+exit)) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, envFile
}

func TestIdentityAsksTheCLIAboutTheHome(t *testing.T) {
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "secret")
	t.Setenv("CLAUDE_CONFIG_DIR", "/the/daemons/own")
	bin, envFile := fakeAuthCLI(t, `{"loggedIn":true,"authMethod":"claude.ai","email":"a@example.com","orgName":"Example","subscriptionType":"team"}`, 0)
	id, err := Provider{}.Identity(context.Background(), bin, "/home/q")
	if err != nil || !id.SignedIn || id.Email != "a@example.com" || id.Plan != "team" || id.Auth != provider.AuthSubscription {
		t.Fatalf("id = %+v err = %v", id, err)
	}
	b, _ := os.ReadFile(envFile)
	if got := strings.TrimSpace(string(b)); got != "auth status --json home=/home/q token=" {
		t.Errorf("the CLI was run as %q", got)
	}

	// A home nobody is signed in to: the CLI fails, and still says so.
	bin, _ = fakeAuthCLI(t, `{"loggedIn":false,"authMethod":"none"}`, 1)
	if id, err := (Provider{}).Identity(context.Background(), bin, "/home/q"); err != nil || id.SignedIn {
		t.Errorf("signed out: id = %+v err = %v", id, err)
	}
	// No answer at all is an error, not "signed out".
	bin, _ = fakeAuthCLI(t, `oops`, 1)
	if _, err := (Provider{}).Identity(context.Background(), bin, "/home/q"); err == nil {
		t.Error("a CLI that gave no answer was read as one")
	}
	if _, err := (Provider{}).Identity(context.Background(), filepath.Join(t.TempDir(), "missing"), "/home/q"); err == nil {
		t.Error("a missing CLI gave an identity")
	}
}
