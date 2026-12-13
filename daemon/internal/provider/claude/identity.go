package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

var _ provider.IdentityReader = Provider{}

// authStatus is what `claude auth status --json` prints. It names the
// account and never the login itself.
type authStatus struct {
	LoggedIn         *bool  `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	Email            string `json:"email"`
	OrgName          string `json:"orgName"`
	SubscriptionType string `json:"subscriptionType"`
}

// Identity asks the CLI who is signed in under a home. The CLI answers from
// its own files, without the network. Whatever in the daemon's environment
// would point the CLI at another home, another server or another login is
// left out, so the answer is about the home and nothing else.
func (Provider) Identity(ctx context.Context, binary, home string) (provider.Identity, error) {
	cmd := exec.CommandContext(ctx, binary, "auth", "status", "--json")
	cmd.Env = identityEnv(os.Environ(), home)
	// A home nobody is signed in to answers with JSON and a failing exit
	// status: the output is what counts.
	out, runErr := cmd.Output()
	id, err := parseAuthStatus(out)
	if err != nil && runErr != nil {
		return provider.Identity{}, runErr
	}
	return id, err
}

// identityEnv is env without the variables that steer the CLI, and with the
// home set.
//
// For ~/.claude the home is left unset, as it is for the sessions that run
// there: with the variable set, even to that same directory, the CLI reads
// its account from a file inside the directory and not from the one beside
// it that those sessions use, and names nobody.
func identityEnv(env []string, home string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == homeEnv || strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "CLAUDE_CODE_") {
			continue
		}
		out = append(out, kv)
	}
	if filepath.Clean(home) == userHome() {
		return out
	}
	return append(out, homeEnv+"="+home)
}

func parseAuthStatus(out []byte) (provider.Identity, error) {
	out = bytes.TrimSpace(out)
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	var st authStatus
	if len(out) == 0 || json.Unmarshal(out, &st) != nil || st.LoggedIn == nil {
		return provider.Identity{}, errors.New("claude auth status gave no answer")
	}
	if !*st.LoggedIn {
		return provider.Identity{}, nil
	}
	id := provider.Identity{SignedIn: true, Email: st.Email, Org: st.OrgName, Plan: st.SubscriptionType, Auth: st.AuthMethod}
	if st.AuthMethod == "claude.ai" {
		// A subscription login: the kind that has five-hour and weekly
		// allowances.
		id.Auth = provider.AuthSubscription
	}
	return id, nil
}
