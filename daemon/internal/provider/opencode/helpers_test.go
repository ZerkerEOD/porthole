package opencode

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider/opencode/opencodetest"
)

const (
	fxSession = opencodetest.Session
	fxCwd     = opencodetest.Cwd
)

// seed creates a database with the fixture session in dir.
func seed(t *testing.T, dir string) (string, *sql.DB) {
	t.Helper()
	return opencodetest.Seed(t, dir)
}

// tempStore seeds a database in a fresh data folder and returns the
// folder's real path, the database and its writer.
func tempStore(t *testing.T) (dir, path string, w *sql.DB) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, w = seed(t, dir)
	return dir, path, w
}

func run(t *testing.T, w *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := w.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// sql_DB and sql_Open keep the other test file free of the database import.
type sql_DB = sql.DB

func sql_Open(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
}

// forgetServiceNames makes the services nameless again, as before any
// server was asked, for a test that expects their ids.
func forgetServiceNames(t *testing.T) {
	t.Helper()
	listMu.Lock()
	serviceNames = map[string]string{}
	listMu.Unlock()
}

// startScreenWaitFor sets how long a screen is waited for and returns what
// it was, for a test of a screen that never comes.
func startScreenWaitFor(d time.Duration) time.Duration {
	old := startScreenWait
	startScreenWait = d
	return old
}
