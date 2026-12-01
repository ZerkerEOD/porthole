package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// The answer of account/rateLimits/read as codex-cli 0.163 gives it.
const liveAnswer = `{"ordinaryUsageAllowed":true,"rateLimits":{"limitId":"codex","limitName":null,"primary":{"usedPercent":31,"windowDurationMins":300,"resetsAt":1796133079},"secondary":{"usedPercent":54,"windowDurationMins":10080,"resetsAt":1796244586},"credits":{"hasCredits":false,"unlimited":false,"balance":"0"},"planType":"plus","rateLimitReachedType":null},"rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":31,"windowDurationMins":300,"resetsAt":1796133079},"secondary":{"usedPercent":54,"windowDurationMins":10080,"resetsAt":1796244586},"planType":"plus"},"codex_spark":{"limitId":"codex_spark","limitName":"Spark","primary":{"usedPercent":7,"windowDurationMins":300,"resetsAt":1796133079},"secondary":null,"planType":"plus"}},"rateLimitResetCredits":{"availableCount":3,"credits":[]}}`

// fakeCodex writes a stand-in CLI: a shell script that speaks the app
// server's line protocol. onRead is what it does with the usage request.
func fakeCodex(t *testing.T, onRead string) (bin, home string) {
	t.Helper()
	dir := t.TempDir()
	home = filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "codex")
	script := "#!/bin/sh\n" +
		"[ \"$1\" = app-server ] || exit 9\n" +
		"[ \"$CODEX_HOME\" = '" + home + "' ] || exit 8\n" +
		"while IFS= read -r line; do\n" +
		"  case \"$line\" in\n" +
		"    *'\"method\":\"initialize\"'*) printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"method\":\"remoteControl/status/changed\",\"params\":{}}' '{\"id\":1,\"result\":{\"userAgent\":\"x\"}}';;\n" +
		"    *'account/rateLimits/read'*) " + onRead + ";;\n" +
		"  esac\n" +
		"done\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, home
}

func TestLiveUsage(t *testing.T) {
	bin, home := fakeCodex(t, `printf '%s\n' '{"id":2,"result":`+liveAnswer+`}'`)
	start := time.Now()
	u, err := Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Binary: bin, ProfileDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s: the server was not stopped once it had answered", d)
	}
	rl := u.RateLimits
	if rl == nil || rl.Plan != "plus" || u.Plan != "plus" || rl.Primary.UsedPercent != 31 || rl.Primary.WindowMinutes != 300 || rl.Secondary.UsedPercent != 54 || rl.Secondary.WindowMinutes != 10080 {
		t.Fatalf("rate limits = %+v", rl)
	}
	if want := time.Unix(1796133079, 0); !rl.Primary.ResetsAt.Equal(want) {
		t.Fatalf("resets at %s, want %s", rl.Primary.ResetsAt, want)
	}
	// A limit of its own beside the main one; the main one is not repeated.
	if len(u.Limits) != 1 || u.Limits[0].Label != "Spark 5h" || u.Limits[0].UsedPercent != 7 {
		t.Fatalf("limits = %+v", u.Limits)
	}
	if len(u.Stats) != 1 || u.Stats[0].Label != "Limit resets" || u.Stats[0].Value != "3" {
		t.Fatalf("stats = %+v", u.Stats)
	}
}

func TestLiveUsageFailures(t *testing.T) {
	old := liveTimeout
	liveTimeout = 400 * time.Millisecond
	t.Cleanup(func() { liveTimeout = old })
	for name, c := range map[string]struct{ onRead, want string }{
		"the service says no":    {`printf '%s\n' '{"id":2,"error":{"code":-32600,"message":"Not logged in\nrun codex login"}}'`, "Not logged in"},
		"no rate limits in it":   {`printf '%s\n' '{"id":2,"result":{"rateLimits":null}}'`, "without rate limits"},
		"silence":                {`sleep 30`, "in time"},
		"the server goes away":   {`exit 3`, "no answer"},
		"an answer that is junk": {`printf '%s\n' 'not json' '{"id":2,"result":"x"}'`, "without rate limits"},
	} {
		bin, home := fakeCodex(t, c.onRead)
		start := time.Now()
		u, err := Provider{}.LiveUsage(t.Context(), provider.LiveUsageEnv{Binary: bin, ProfileDir: home})
		if err == nil || !strings.Contains(err.Error(), c.want) || u.RateLimits != nil {
			t.Errorf("%s: %+v, %v; want an error with %q", name, u, err, c.want)
		}
		if strings.Contains(err.Error(), "\n") || len(err.Error()) > 200 {
			t.Errorf("%s: error is not one short line: %q", name, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %s", name, d)
		}
	}
	// A CLI from before the app server, or none at all.
	dir := t.TempDir()
	oldCLI := filepath.Join(dir, "codex")
	if err := os.WriteFile(oldCLI, []byte("#!/bin/sh\necho \"error: unrecognized subcommand\" >&2\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (Provider{}).LiveUsage(t.Context(), provider.LiveUsageEnv{Binary: oldCLI, ProfileDir: dir}); err == nil {
		t.Error("an old CLI gave usage")
	}
	if _, err := (Provider{}).LiveUsage(t.Context(), provider.LiveUsageEnv{Binary: filepath.Join(dir, "missing"), ProfileDir: dir}); err == nil {
		t.Error("a missing CLI gave usage")
	}
}
