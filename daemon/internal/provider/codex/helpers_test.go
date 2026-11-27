package codex

import (
	"errors"
	"os"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }

func isConflict(err error) bool { return errors.Is(err, provider.ErrHookConflict) }
