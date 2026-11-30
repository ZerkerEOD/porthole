package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// efforts are the values of --effort.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

var _ provider.ModelLister = Provider{}

// modelsTimeout bounds `agy models`, which asks the service.
const modelsTimeout = 30 * time.Second

// Models runs `agy models`, which prints one "id<TAB>label" line per model
// the signed-in account can use. Without a sign-in, or offline, it prints
// none and the list is empty.
func (Provider) Models(ctx context.Context, env provider.ModelEnv) []provider.Model {
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, env.Binary, "models")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseModels(out)
}

func parseModels(out []byte) []provider.Model {
	var models []provider.Model
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		id, label, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue // a progress line
		}
		id, label = strings.TrimSpace(id), strings.TrimSpace(label)
		if !provider.SafeArg(id) || len(label) > 80 {
			continue
		}
		models = append(models, provider.Model{ID: id, Label: label})
	}
	return models
}
